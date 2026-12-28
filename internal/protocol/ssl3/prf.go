package ssl3

import (
	"crypto/md5"
	"crypto/sha1"
	"encoding/binary"
	"hash"
)

// Sender labels of the Finished message (RFC 6101 section 5.6.9).
var (
	SenderClient = []byte("CLNT")
	SenderServer = []byte("SRVR")
)

// MasterSecret is RFC 6101 section 6.1's master_secret.
func MasterSecret(preMaster, clientRandom, serverRandom []byte) []byte {
	return derive(preMaster, clientRandom, serverRandom, 48)
}

// KeyBlock is the first n bytes of RFC 6101 section 6.2.2's key_block.
func KeyBlock(master, serverRandom, clientRandom []byte, n int) []byte {
	return derive(master, serverRandom, clientRandom, n)
}

// derive is MD5(secret + SHA('A' + secret + r1 + r2)) + MD5(secret +
// SHA('BB' + ...)) + ..., cut to n bytes (at most 26 rounds).
func derive(secret, r1, r2 []byte, n int) []byte {
	out := make([]byte, 0, n+md5.Size)
	for i := 0; len(out) < n && i < 26; i++ {
		s := sha1.New()
		s.Write(pad('A'+byte(i), i+1))
		s.Write(secret)
		s.Write(r1)
		s.Write(r2)
		m := md5.New()
		m.Write(secret)
		m.Write(s.Sum(nil))
		out = m.Sum(out)
	}
	return out[:n]
}

// MACAlgorithm is a cipher suite's record MAC hash.
type MACAlgorithm int

const (
	MACMD5 MACAlgorithm = iota
	MACSHA1
)

func (a MACAlgorithm) new() hash.Hash {
	if a == MACSHA1 {
		return sha1.New()
	}
	return md5.New()
}

// Size is the MAC length in bytes.
func (a MACAlgorithm) Size() int {
	if a == MACSHA1 {
		return sha1.Size
	}
	return md5.Size
}

// padLength is the pad_1/pad_2 length: 48 bytes for MD5, 40 for SHA.
func (a MACAlgorithm) padLength() int {
	if a == MACSHA1 {
		return 40
	}
	return 48
}

// MAC is the record MAC of RFC 6101 (section 5.2.3, first subsection):
// hash(secret + pad_2 + hash(secret + pad_1 + seq_num + type + length + content)).
func MAC(alg MACAlgorithm, secret []byte, seq uint64, typ uint8, content []byte) []byte {
	var hdr [11]byte
	binary.BigEndian.PutUint64(hdr[:8], seq)
	hdr[8] = typ
	binary.BigEndian.PutUint16(hdr[9:], uint16(len(content)))
	inner := alg.new()
	inner.Write(secret)
	inner.Write(pad(0x36, alg.padLength()))
	inner.Write(hdr[:])
	inner.Write(content)
	outer := alg.new()
	outer.Write(secret)
	outer.Write(pad(0x5c, alg.padLength()))
	outer.Write(inner.Sum(nil))
	return outer.Sum(nil)
}

// Finished is RFC 6101 section 5.6.9's Finished body (36 bytes) over the
// handshake messages sent before it, for sender SenderClient or SenderServer.
func Finished(master, transcript, sender []byte) []byte {
	out := finishedHash(MACMD5, master, transcript, sender)
	return append(out, finishedHash(MACSHA1, master, transcript, sender)...)
}

func finishedHash(alg MACAlgorithm, master, transcript, sender []byte) []byte {
	inner := alg.new()
	inner.Write(transcript)
	inner.Write(sender)
	inner.Write(master)
	inner.Write(pad(0x36, alg.padLength()))
	outer := alg.new()
	outer.Write(master)
	outer.Write(pad(0x5c, alg.padLength()))
	outer.Write(inner.Sum(nil))
	return outer.Sum(nil)
}

func pad(b byte, n int) []byte {
	p := make([]byte, n)
	for i := range p {
		p[i] = b
	}
	return p
}
