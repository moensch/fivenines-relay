package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// maxRecord is the longest value a GATT read returns (the ATT limit).
const maxRecord = 512

// joinInfo is the record a phone reads over GATT. The field names are the ones of a fivenines:// join link
// (docs/ble.md): the app turns it into a link and joins like after a QR scan.
type joinInfo struct {
	Code  string `json:"code"`
	Relay string `json:"relay"`
	WiFi  string `json:"wifi"`
	WPW   string `json:"wpw"`
}

// source builds the join record. The code comes from the host on this machine (GET /healthz) every time a
// phone reads, so a new incident code shows up without restarting anything. If the host doesn't answer, the
// last code it gave is used; -code pins one. A public host (--public: rooms on demand) has no code to give: its
// record has an empty code, which a join link calls setup-only (add the server, pick Host or Join in the app).
type source struct {
	fixed   joinInfo // relay, wifi, wpw (and code when pinned)
	hostURL string   // e.g. http://127.0.0.1:8765; empty = only the pinned code
	client  *http.Client

	mu       sync.Mutex
	lastCode string
}

func newSource(fixed joinInfo, hostURL string) *source {
	return &source{fixed: fixed, hostURL: hostURL, client: &http.Client{Timeout: time.Second}}
}

// record is the JSON for a read.
func (s *source) record(ctx context.Context) ([]byte, error) {
	info := s.fixed
	if info.Code == "" {
		code, err := s.hostCode(ctx)
		if err != nil {
			return nil, err
		}
		info.Code = code
	}
	b, err := json.Marshal(info)
	if err != nil {
		return nil, err
	}
	if len(b) > maxRecord {
		return nil, fmt.Errorf("join record is %d bytes, GATT allows %d", len(b), maxRecord)
	}
	return b, nil
}

// hostCode asks the host for its incident code, falling back to the last one it gave.
func (s *source) hostCode(ctx context.Context) (string, error) {
	code, err := s.fetchCode(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		s.lastCode = code
		return code, nil
	}
	if s.lastCode != "" {
		return s.lastCode, nil
	}
	return "", err
}

func (s *source) fetchCode(ctx context.Context) (string, error) {
	if s.hostURL == "" {
		return "", errors.New("no incident code: pass -code or -host")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.hostURL+"/healthz", nil)
	if err != nil {
		return "", err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("host: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("host: %s", resp.Status)
	}
	var h struct {
		Public    bool `json:"public"`
		Incidents []struct {
			Code string `json:"code"`
		} `json:"incidents"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<16)).Decode(&h); err != nil {
		return "", fmt.Errorf("host /healthz: %w", err)
	}
	if h.Public {
		return "", nil
	}
	if len(h.Incidents) == 0 || h.Incidents[0].Code == "" {
		return "", errors.New("host has no incident to join")
	}
	return h.Incidents[0].Code, nil
}
