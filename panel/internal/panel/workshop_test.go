package panel

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func makeMinimalVPK() []byte {
	// Valid VPK v1 with empty directory tree (just 3 NUL terminators: ext="", path="", file="")
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0x55aa1234))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(1))
	buf.Write([]byte{0})
	return buf.Bytes()
}

func TestParseWorkshopURL(t *testing.T) {
	valid := []struct {
		raw  string
		want string
	}{
		{"https://steamcommunity.com/sharedfiles/filedetails/?id=2396847377", "2396847377"},
		{"https://steamcommunity.com/workshop/filedetails?id=170392241&searchtext=yama", "170392241"},
		{"https://steamcommunity.com:443/sharedfiles/filedetails/?id=123", "123"},
	}
	for _, tc := range valid {
		got, err := parseWorkshopURL(tc.raw)
		if err != nil || got != tc.want {
			t.Fatalf("parseWorkshopURL(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
		}
	}

	invalid := []string{
		"",
		"http://steamcommunity.com/sharedfiles/filedetails/?id=123",
		"https://user:pass@steamcommunity.com/sharedfiles/filedetails/?id=123",
		"https://steamcommunity.com:8443/sharedfiles/filedetails/?id=123",
		"https://evil.example/sharedfiles/filedetails/?id=123",
		"https://steamcommunity.com/id/someone",
		"https://steamcommunity.com/sharedfiles/filedetails/?id=0",
		"https://steamcommunity.com/sharedfiles/filedetails/?id=-5",
		"https://steamcommunity.com/sharedfiles/filedetails/?id=abc",
	}
	for _, raw := range invalid {
		if got, err := parseWorkshopURL(raw); err == nil {
			t.Fatalf("parseWorkshopURL(%q) = %q, want error", raw, got)
		}
	}
}

func TestWorkshopHTTPAndCollectionPartialAndNoOverwrite(t *testing.T) {
	modsDir := t.TempDir()
	disabledDir := filepath.Join(modsDir, "addons", "disabled")
	if err := os.MkdirAll(disabledDir, 0755); err != nil {
		t.Fatal(err)
	}
	existingDisabled := filepath.Join(disabledDir, "workshop-1002.vpk")
	if err := os.WriteFile(existingDisabled, []byte("keep-me"), 0644); err != nil {
		t.Fatal(err)
	}

	vpkBytes := makeMinimalVPK()
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.steampowered.com":
			body, _ := io.ReadAll(r.Body)
			q := string(body)
			if strings.Contains(r.URL.Path, "GetCollectionDetails") {
				return jsonResp(`{"response":{"collectiondetails":[{"publishedfileid":"9000","result":1,"children":[{"publishedfileid":"1001"},{"publishedfileid":"1002"},{"publishedfileid":"1003"},{"publishedfileid":"1004"}]}]}}`), nil
			}
			if strings.Contains(q, "publishedfileids%5B0%5D=9000") {
				return jsonResp(`{"response":{"publishedfiledetails":[{"publishedfileid":"9000","result":1,"consumer_app_id":550,"title":"Col","filename":"steamworkshop/collection/9000.jpg","file_url":"https://images.steamusercontent.com/9000.jpg"}]}}`), nil
			}
			return jsonResp(`{"response":{"publishedfiledetails":[` +
				`{"publishedfileid":"1001","result":1,"consumer_app_id":550,"title":"Resource Pack","filename":"res.vpk","file_size":"13","file_url":"https://cdn.steamusercontent.com/ugc/1/res.vpk"},` +
				`{"publishedfileid":"1002","result":1,"consumer_app_id":550,"title":"Already Disabled","filename":"dup.vpk","file_size":"13","file_url":"https://cdn.steamusercontent.com/ugc/2/dup.vpk"},` +
				`{"publishedfileid":"1003","result":1,"consumer_app_id":4000,"title":"GMod Item","filename":"gmod.vpk","file_size":"13","file_url":"https://cdn.steamusercontent.com/ugc/3/gmod.vpk"},` +
				`{"publishedfileid":"1004","result":1,"consumer_app_id":550,"title":"Bad HTML","filename":"bad.vpk","file_size":"18","file_url":"https://cdn.steamusercontent.com/ugc/4/bad.vpk"}` +
				`]}}`), nil
		case "cdn.steamusercontent.com":
			if strings.Contains(r.URL.Path, "bad.vpk") {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("<html>error</html>")), Header: make(http.Header)}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(vpkBytes)), Header: make(http.Header)}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
		}
	})

	p, _ := newWorkshopTestPanel(t, modsDir, rt)

	// GET an empty queue.
	rec := httptest.NewRecorder()
	p.workshopStatus(rec, httptest.NewRequest(http.MethodGet, "/api/workshop", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", rec.Code)
	}
	var initial workshopSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &initial); err != nil || initial.Jobs == nil || len(initial.Jobs) != 0 {
		t.Fatalf("initial queue = %s (%v)", rec.Body, err)
	}

	// POST invalid URL -> 400
	rec = httptest.NewRecorder()
	p.workshopStart(rec, httptest.NewRequest(http.MethodPost, "/api/workshop", strings.NewReader(`{"url":"http://evil.com/"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST invalid = %d, want 400", rec.Code)
	}

	// POST valid collection -> 202
	rec = httptest.NewRecorder()
	p.workshopStart(rec, httptest.NewRequest(http.MethodPost, "/api/workshop", strings.NewReader(`{"url":"https://steamcommunity.com/sharedfiles/filedetails/?id=9000"}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST valid = %d, want 202 (%s)", rec.Code, rec.Body.String())
	}

	final := awaitWorkshopJob(t, p, "9000")
	if final.State != "partial" || final.Total != 4 || final.Finished != 4 || len(final.Items) != 4 {
		t.Fatalf("final status = %+v, want partial 4/4", final)
	}
	if temps, _ := filepath.Glob(filepath.Join(modsDir, "addons", ".workshop-*.tmp")); len(temps) != 0 {
		t.Fatalf("expected temp files cleaned up, found: %v", temps)
	}
	if final.Items[0].Status != "installed" || final.Items[1].Status != "skipped" || final.Items[2].Status != "failed" || final.Items[3].Status != "failed" {
		t.Fatalf("unexpected item statuses: %+v", final.Items)
	}
	if _, err := os.Stat(filepath.Join(modsDir, "addons", "workshop-1001.vpk")); err != nil {
		t.Fatalf("expected workshop-1001.vpk installed: %v", err)
	}
	if got, _ := os.ReadFile(existingDisabled); string(got) != "keep-me" {
		t.Fatalf("disabled duplicate was overwritten: %q", string(got))
	}
	if !p.pending {
		t.Fatalf("expected p.pending = true after install")
	}
}

func TestWorkshopSingleItemCompleteAndOverwriteRace(t *testing.T) {
	modsDir := t.TempDir()
	vpkBytes := makeMinimalVPK()

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.steampowered.com":
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "2001") {
				return jsonResp(`{"response":{"publishedfiledetails":[{"publishedfileid":"2001","result":1,"consumer_app_id":550,"title":"Single Map","filename":"single.vpk","file_size":"13","file_url":"https://cdn.steamusercontent.com/ugc/2001/single.vpk"}]}}`), nil
			}
			return jsonResp(`{"response":{"publishedfiledetails":[{"publishedfileid":"2002","result":1,"consumer_app_id":550,"title":"Race Map","filename":"race.vpk","file_size":"13","file_url":"https://cdn.steamusercontent.com/ugc/2002/race.vpk"}]}}`), nil
		case "cdn.steamusercontent.com":
			if strings.Contains(r.URL.Path, "race.vpk") {
				// Simulate host writer creating destination during CDN transfer
				_ = os.WriteFile(filepath.Join(modsDir, "addons", "workshop-2002.vpk"), []byte("host-file"), 0644)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(vpkBytes)), Header: make(http.Header)}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
		}
	})

	// Standalone item -> complete.
	p1, _ := newWorkshopTestPanel(t, modsDir, rt)
	rec := httptest.NewRecorder()
	p1.workshopStart(rec, httptest.NewRequest(http.MethodPost, "/api/workshop", strings.NewReader(`{"url":"https://steamcommunity.com/sharedfiles/filedetails/?id=2001"}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST 2001 = %d, want 202", rec.Code)
	}
	s1 := awaitWorkshopJob(t, p1, "2001")
	if s1.State != "complete" || s1.Total != 1 || s1.Finished != 1 || len(s1.Items) != 1 || s1.Items[0].Status != "installed" {
		t.Fatalf("unexpected 2001 status: %+v", s1)
	}

	// Overwrite race during CDN transfer -> skipped, host file preserved, temp cleaned.
	p2, _ := newWorkshopTestPanel(t, modsDir, rt)
	rec = httptest.NewRecorder()
	p2.workshopStart(rec, httptest.NewRequest(http.MethodPost, "/api/workshop", strings.NewReader(`{"url":"https://steamcommunity.com/sharedfiles/filedetails/?id=2002"}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST 2002 = %d, want 202", rec.Code)
	}
	s2 := awaitWorkshopJob(t, p2, "2002")
	if s2.State != "complete" || len(s2.Items) != 1 || s2.Items[0].Status != "skipped" {
		t.Fatalf("unexpected 2002 status: %+v", s2)
	}
	if got, _ := os.ReadFile(filepath.Join(modsDir, "addons", "workshop-2002.vpk")); string(got) != "host-file" {
		t.Fatalf("host-file was overwritten: %q", string(got))
	}
	if temps, _ := filepath.Glob(filepath.Join(modsDir, "addons", ".workshop-*.tmp")); len(temps) != 0 {
		t.Fatalf("expected temp files cleaned up, found: %v", temps)
	}
}

func newWorkshopTestPanel(t *testing.T, modsDir string, rt http.RoundTripper) (*panel, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	p := &panel{
		gameDir: t.TempDir(), modsDir: modsDir,
		operation: make(chan struct{}, 1), ctx: ctx,
		workshop: workshopService{
			client:   &http.Client{Transport: rt, Timeout: 5 * time.Second},
			dlClient: &http.Client{Transport: rt},
		},
	}
	p.startWorkshopWorker()
	t.Cleanup(func() {
		cancel()
		p.workshop.wait()
	})
	return p, cancel
}

func awaitWorkshopJob(t *testing.T, p *panel, id string) workshopJob {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var changed <-chan struct{}
	var bytes int64
	for {
		snapshot, next, downloaded := p.workshop.streamSnapshot(changed, bytes)
		changed, bytes = next, downloaded
		for _, job := range snapshot.Jobs {
			if job.WorkshopID == id && job.State != "queued" && job.State != "running" {
				return job
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for Workshop job %s: %v", id, ctx.Err())
		case <-changed:
		}
	}
}

func jsonResp(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}
}
