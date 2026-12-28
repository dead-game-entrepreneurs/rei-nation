package bf2142

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// linkPath is renwspy's EA account link endpoint (renwspy docs/services/ealink.md).
const linkPath = "/api/ea/v1/link"

// linkRequest and linkResponse are the endpoint's JSON.
type linkRequest struct {
	AccountID int64  `json:"account_id"`
	Account   string `json:"account"`
	PersonaID int64  `json:"persona_id,omitempty"`
	Persona   string `json:"persona,omitempty"`
	Ticket    bool   `json:"ticket,omitempty"`
}

type linkResponse struct {
	UserID    int64  `json:"user_id"`
	ProfileID int64  `json:"profile_id"`
	Ticket    string `json:"ticket,omitempty"`
	Challenge string `json:"challenge,omitempty"`
}

// Linker gives accounts and personas their GameSpy user and profile IDs and
// GP pre-auth tickets. Tests replace it.
type Linker interface {
	Link(ctx context.Context, r linkRequest) (linkResponse, error)
}

// errLinkRefused is a 409 or 422 answer: renwspy refused the name or IDs.
var errLinkRefused = errors.New("renwspy refused the link")

// httpLinker calls renwspy over loopback HTTP with the shared token.
type httpLinker struct {
	url, token string
	client     *http.Client
}

func newHTTPLinker(base, token string) *httpLinker {
	return &httpLinker{url: strings.TrimRight(base, "/") + linkPath, token: token,
		client: &http.Client{Timeout: 3 * time.Second}}
}

func (h *httpLinker) Link(ctx context.Context, r linkRequest) (linkResponse, error) {
	body, err := json.Marshal(r)
	if err != nil {
		return linkResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url, bytes.NewReader(body))
	if err != nil {
		return linkResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+h.token)
	res, err := h.client.Do(req)
	if err != nil {
		return linkResponse{}, fmt.Errorf("renwspy link: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 256))
		err := fmt.Errorf("renwspy link: %s: %s", res.Status, strings.TrimSpace(string(msg)))
		if res.StatusCode == http.StatusConflict || res.StatusCode == http.StatusUnprocessableEntity {
			err = fmt.Errorf("%w: %w", errLinkRefused, err)
		}
		return linkResponse{}, err
	}
	var out linkResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&out); err != nil {
		return linkResponse{}, fmt.Errorf("renwspy link: %w", err)
	}
	if out.UserID <= 0 || out.ProfileID <= 0 || (r.Ticket && out.Ticket == "") {
		return linkResponse{}, errors.New("renwspy link: incomplete answer")
	}
	return out, nil
}
