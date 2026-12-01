package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func (s *workshopService) postSteamAPI(ctx context.Context, path, api string, form url.Values, payload any) error {
	endpoint := strings.TrimRight(s.apiBase, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to reach Steam %s API", api)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Steam %s API returned HTTP %d", api, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIBodyBytes)).Decode(payload); err != nil {
		return errors.New("invalid response from Steam " + api + " API")
	}
	return nil
}
