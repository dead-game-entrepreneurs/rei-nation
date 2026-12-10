package tsfp

import (
	"bytes"
	"context"
	"encoding/base64"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
)

type uploadStore struct {
	storage.TSFPStore
	meta    storage.TSFPMapMeta
	content []byte
}

func (s *uploadStore) TSFPMaps(_ context.Context, _ string, visit func(storage.TSFPMap) bool) error {
	if s.content != nil {
		visit(storage.TSFPMap{ID: 310, Owner: 42, Meta: s.meta, Size: len(s.content)})
	}
	return nil
}

func (s *uploadStore) CreateTSFPMap(_ context.Context, _ int64, _ string, meta storage.TSFPMapMeta, content []byte) (int64, error) {
	s.meta, s.content = meta, content
	return 310, nil
}

// retailUpload builds an AddBlob shaped like the legacy uploads: a full-size
// map, ICONID=-1, FORMATTYPE=6 and 13 game-mode attributes.
func retailUpload(owner int64, iconID string) []string {
	raw := bytes.Repeat([]byte{0x5a, 0x01, 0x00, 0xc3}, maxMapSize/4+1)[:maxMapSize]
	pairs := []string{"TXN", "AddBlob", "NAME", "Synthetic Arena", "OWNERID", strconv.FormatInt(owner, 10),
		"OWNERTYPE", "1", "TYPE", "2", "FORMATTYPE", "6", "ICONID", iconID, "VERSION", "1",
		"SHORTDESCRIPTION", "synthetic", "LONGDESCRIPTION", "synthetic map", "LOCALE", "en_US",
		"SIZE", strconv.Itoa(len(raw)), "CONTENT", base64.StdEncoding.EncodeToString(raw), "ATTRIBUTES.[]", "13"}
	for i, name := range []string{"bagtag", "ctf", "deathmatch", "zones", "assault", "escort", "flametag",
		"story", "mmtest", "platform", "CARS", "CATS", "TEAMS"} {
		key := "ATTRIBUTES." + strconv.Itoa(i) + "."
		pairs = append(pairs, key+"NAME", name, key+"TYPE", "1", key+"VALUE", "1")
	}
	return pairs
}

// sendFragmented splits a client transaction into FESL fragments and returns
// the handler's reply to the reassembled frame.
func sendFragmented(t *testing.T, f *fesl, s *feslSession, pairs []string) map[string]string {
	t.Helper()
	encoded := base64.StdEncoding.EncodeToString([]byte(packet("blob", pairs...).Body + "\x00"))
	total := strconv.Itoa(len(encoded))
	for len(encoded) > 0 {
		n := min(len(encoded), fragmentLimit)
		frame := packet("blob", "size", total, "data", encoded[:n])
		frame.Code = [4]byte{0xf0, 0, 0, 7}
		encoded = encoded[n:]
		in, ready, err := s.receive(frame)
		require.NoError(t, err, "reassemble upload")
		if ready {
			out := f.respond(context.Background(), s, in)
			require.Len(t, out, 1, "upload reply frames")
			return fields(out[0])
		}
	}
	require.FailNow(t, "upload never completed reassembly")
	return nil
}

// listMaps requests the first catalog page and returns its reply fields.
func listMaps(t *testing.T, f *fesl, s *feslSession) map[string]string {
	t.Helper()
	in := packet("blob", "TXN", "ListBlobInfo", "MAXRECORDS", "30")
	in.Code = [4]byte{0xc0, 0, 0, 8}
	out := f.respond(context.Background(), s, in)
	require.Len(t, out, 1, "catalog page frames")
	return fields(out[0])
}

func TestRetailMapUploadIsAccepted(t *testing.T) {
	store := &uploadStore{}
	f := &fesl{content: store, log: slog.New(slog.DiscardHandler)}
	s := &feslSession{persona: storage.Persona{ID: 42, Name: "Synthetic"}}
	reply := sendFragmented(t, f, s, retailUpload(42, "-1"))
	require.Empty(t, reply["ERRORCODE"], "retail upload was rejected: %v", reply)
	require.Equal(t, "310", reply["BLOBID"], "retail upload was rejected: %v", reply)
	require.Equal(t, "-1", store.meta.IconID, "stored ICONID")
	require.Equal(t, "6", store.meta.FormatType, "stored FORMATTYPE")
	require.Len(t, store.meta.Attributes, 13, "stored attributes")
	require.Len(t, store.content, maxMapSize, "stored content")
}

func TestPaddedMapIDsAreStoredCanonically(t *testing.T) {
	store := &uploadStore{}
	f := &fesl{content: store, log: slog.New(slog.DiscardHandler)}
	s := &feslSession{persona: storage.Persona{ID: 42, Name: "Synthetic"}}
	reply := sendFragmented(t, f, s, retailUpload(42, "-0000000001"))
	require.Empty(t, reply["ERRORCODE"], "padded ICONID was rejected: %v", reply)
	require.Equal(t, "-1", store.meta.IconID, "stored ICONID")
	page := listMaps(t, f, s)
	require.Empty(t, page["ERRORCODE"], "catalog does not list the canonical map: %v", page)
	require.Equal(t, "1", page["BLOBS.[]"], "catalog does not list the canonical map: %v", page)
	require.Equal(t, "-1", page["BLOBS.0.ICONID"], "catalog does not list the canonical map: %v", page)
}

func TestRejectedMapUploadLogsCause(t *testing.T) {
	var logs bytes.Buffer
	store := &uploadStore{}
	f := &fesl{content: store, log: slog.New(slog.NewTextHandler(&logs, nil))}
	s := &feslSession{conn: 9, persona: storage.Persona{ID: 42, Name: "Synthetic"}}
	padded := strings.Repeat("0", 4000) + "1"
	for _, icon := range []string{"x", "+1", "4294967295", padded} {
		logs.Reset()
		reply := sendFragmented(t, f, s, retailUpload(42, icon))
		require.Equal(t, "21", reply["ERRORCODE"], "ICONID=%.20q was accepted: %v", icon, reply)
		for _, want := range []string{"cause=format", "conn=9", "command=AddBlob", "error=21"} {
			require.Contains(t, logs.String(), want, "ICONID=%.20q rejection log lacks %s", icon, want)
		}
	}
	require.Nil(t, store.content, "a rejected upload reached storage")
	page := listMaps(t, f, s)
	require.Empty(t, page["ERRORCODE"], "catalog failed after rejected uploads: %v", page)
	require.Equal(t, "0", page["BLOBS.[]"], "catalog failed after rejected uploads: %v", page)
	reply := sendFragmented(t, f, s, retailUpload(7, "-1"))
	require.Equal(t, "21", reply["ERRORCODE"], "upload for another persona was accepted: %v", reply)
}
