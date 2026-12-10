// Package statstest checks /api/v1/stats documents against the shared
// revival-stats/v1 schema (testdata/stats-v1.schema.json, a verbatim copy of
// the contract docs/stats-api.md describes) and provides an in-memory store
// for synthetic sign-ins.
package statstest

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
)

//go:embed testdata/stats-v1.schema.json
var schemaJSON []byte

// Schema compiles the shared schema with format assertions (date-time) on.
func Schema(t testing.TB) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaJSON))
	require.NoError(t, err)
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	require.NoError(t, c.AddResource("stats-v1.schema.json", doc))
	schema, err := c.Compile("stats-v1.schema.json")
	require.NoError(t, err)
	return schema
}

// Validate checks body against the schema and decodes it.
func Validate(t testing.TB, body []byte) stats.Document {
	t.Helper()
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	require.NoError(t, err, "stats body %s", body)
	require.NoError(t, Schema(t).Validate(value), "stats body %s", body)
	var doc stats.Document
	require.NoError(t, json.Unmarshal(body, &doc))
	return doc
}

// Document builds, validates and decodes the document for titles.
func Document(t testing.TB, titles ...stats.Title) (stats.Document, []byte) {
	t.Helper()
	body, err := stats.Marshal(titles, time.Now())
	require.NoError(t, err)
	return Validate(t, body), body
}

// RequireAbsent fails if any of private appears in body, in any case.
func RequireAbsent(t testing.TB, body []byte, private ...string) {
	t.Helper()
	lower := strings.ToLower(string(body))
	for _, text := range private {
		require.NotContains(t, lower, strings.ToLower(text), "the stats document must not carry %q", text)
	}
}

// Store is an in-memory storage.IdentityStore for synthetic accounts.
type Store struct {
	mu       sync.Mutex
	accounts map[string]storage.Account
	personas map[int64][]storage.Persona
	nextID   int64
}

// NewStore returns an empty store.
func NewStore() *Store {
	return &Store{accounts: make(map[string]storage.Account), personas: make(map[int64][]storage.Persona)}
}

func (s *Store) CreateAccount(_ context.Context, a storage.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.ToLower(a.Name)
	if _, ok := s.accounts[key]; ok {
		return storage.ErrConflict
	}
	s.nextID++
	a.ID = s.nextID
	s.accounts[key] = a
	return nil
}

func (s *Store) Account(_ context.Context, name string) (storage.Account, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.accounts[strings.ToLower(name)]
	return a, ok, nil
}

func (s *Store) CreatePersona(_ context.Context, account int64, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, list := range s.personas {
		for _, p := range list {
			if strings.EqualFold(p.Name, name) {
				return storage.ErrConflict
			}
		}
	}
	s.nextID++
	s.personas[account] = append(s.personas[account], storage.Persona{ID: s.nextID, Name: name})
	return nil
}

func (s *Store) Personas(_ context.Context, account int64) ([]storage.Persona, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]storage.Persona(nil), s.personas[account]...), nil
}

// Ping always succeeds.
func (s *Store) Ping(context.Context) error { return nil }
