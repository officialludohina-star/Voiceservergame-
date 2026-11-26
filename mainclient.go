package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// ErrInvalidToken — Main ne token ko galat / expire bataya.
var ErrInvalidToken = errors.New("invalid token")

// verifyResult — Main server (/api/voice/verify-user) ka jawab.
type verifyResult struct {
	AccountID  string `json:"account_id"`
	RoomExists bool   `json:"room_exists"`
	RoomType   string `json:"room_type"` // "party" | "game"
	InRoom     bool   `json:"in_room"`   // game: room mein khelne wala; party: room ka member
	Blocked    bool   `json:"blocked"`   // kick ki miyaad / ban / block
	Closed     bool   `json:"closed"`    // room band ho chuka
	Seat       int    `json:"seat"`      // -1 = seat par nahi (party 0..9, game 0..3)
	MicOn      bool   `json:"mic_on"`    // false = mic mute
	VoiceOn    bool   `json:"voice_enabled"`
}

type mainClient struct {
	base   string
	secret string
	client *http.Client
}

func newMainClient(cfg Config) *mainClient {
	return &mainClient{
		base:   cfg.MainServerURL,
		secret: cfg.APISecret,
		client: &http.Client{Timeout: cfg.VerifyTimeout},
	}
}

// verify — Main se poochho: ye token kis account ka hai, kis room mein hai, kis seat par hai.
func (m *mainClient) verify(token, roomID string) (verifyResult, error) {
	body, err := json.Marshal(map[string]string{"token": token, "room_id": roomID})
	if err != nil {
		return verifyResult{}, err
	}
	req, err := http.NewRequest(http.MethodPost, m.base+"/api/voice/verify-user", bytes.NewReader(body))
	if err != nil {
		return verifyResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Secret", m.secret)

	resp, err := m.client.Do(req)
	if err != nil {
		return verifyResult{}, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		var out verifyResult
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out); err != nil {
			return verifyResult{}, err
		}
		return out, nil
	case http.StatusUnauthorized:
		return verifyResult{}, ErrInvalidToken
	case http.StatusForbidden:
		return verifyResult{}, errors.New("Main ne API_SECRET reject kiya: dono servers ka secret same karein")
	default:
		return verifyResult{}, fmt.Errorf("main verify status %d", resp.StatusCode)
	}
}
