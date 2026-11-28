package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWorkshopQueueFIFOAndProgress(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
	defer stop()
	modsDir := t.TempDir()
	vpk := makeMinimalVPK()
	const prefixSize = 5
	started := make(chan string, maxWorkshopPending+1)
	prefix, release := make(chan struct{}), make(chan struct{})
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.steampowered.com":
			if err := r.ParseForm(); err != nil {
				return nil, err
			}
			id := r.Form.Get("publishedfileids[0]")
			return jsonResp(fmt.Sprintf(`{"response":{"publishedfiledetails":[{"publishedfileid":"%s","result":1,"consumer_app_id":550,"title":"Map %s","filename":"map.vpk","file_url":"https://cdn.steamusercontent.com/%s.vpk"}]}}`, id, id, id)), nil
		case "cdn.steamusercontent.com":
			id := strings.TrimSuffix(r.URL.Path[1:], ".vpk")
			started <- id
			var body io.Reader = bytes.NewReader(vpk)
			size := int64(len(vpk))
			switch id {
			case "101":
				size = -1
				body = io.MultiReader(
					workshopGatedReader{r.Context(), prefix, bytes.NewReader(vpk[:prefixSize])},
					workshopGatedReader{r.Context(), release, bytes.NewReader(vpk[prefixSize:])},
				)
			case "103":
				// Only cancellation can unblock this download.
				body = io.MultiReader(bytes.NewReader(vpk[:prefixSize]), workshopGatedReader{ctx: r.Context()})
			}
			return &http.Response{StatusCode: http.StatusOK, ContentLength: size, Body: io.NopCloser(body)}, nil
		default:
			return nil, fmt.Errorf("unexpected host %q", r.URL.Host)
		}
	})

	p, cancel := newWorkshopTestPanel(t, modsDir, rt)
	server := httptest.NewUnstartedServer(p.handler("secret"))
	// A byte update after the first snapshot must outlive the HTTP server's absolute write deadline.
	server.Config.WriteTimeout = workshopProgressInterval * 3 / 4
	server.Start()
	t.Cleanup(server.Close)
	do := func(method, path, body string, auth bool) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		if auth {
			req.SetBasicAuth("admin", "secret")
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return res
	}
	enqueue := func(id string, want int) workshopSnapshot {
		t.Helper()
		res := do(http.MethodPost, "/api/workshop", `{"url":"https://steamcommunity.com/sharedfiles/filedetails/?id=`+id+`"}`, true)
		defer res.Body.Close()
		if res.StatusCode != want {
			body, _ := io.ReadAll(res.Body)
			t.Fatalf("enqueue %s = %d, want %d: %s", id, res.StatusCode, want, body)
		}
		var snapshot workshopSnapshot
		if want == http.StatusAccepted {
			if err := json.NewDecoder(res.Body).Decode(&snapshot); err != nil {
				t.Fatal(err)
			}
		}
		return snapshot
	}
	watch := func() (*http.Response, *bufio.Scanner) {
		t.Helper()
		res := do(http.MethodGet, "/api/workshop/events", "", true)
		t.Cleanup(func() { res.Body.Close() })
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/event-stream" || res.Header.Get("X-Accel-Buffering") != "no" {
			t.Fatalf("unexpected SSE response: %v %v", res.Status, res.Header)
		}
		return res, bufio.NewScanner(res.Body)
	}
	awaitDownload := func(want string) {
		t.Helper()
		select {
		case id := <-started:
			if id != want {
				t.Fatalf("download started %s, want %s", id, want)
			}
		case <-ctx.Done():
			t.Fatalf("waiting for download %s: %v", want, ctx.Err())
		}
	}

	unauth := do(http.MethodGet, "/api/workshop/events", "", false)
	unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous stream = %s", unauth.Status)
	}
	stream, events := watch()
	if jobs := readWorkshopEvent(t, events).Jobs; jobs == nil || len(jobs) != 0 {
		t.Fatalf("initial SSE jobs = %+v, want empty array", jobs)
	}
	accepted := enqueue("101", http.StatusAccepted)
	if len(accepted.Jobs) != 1 || accepted.Jobs[0].ID == "" || accepted.Jobs[0].State != "queued" || accepted.Jobs[0].WorkshopID != "101" || accepted.Jobs[0].Items == nil {
		t.Fatalf("unexpected acceptance: %+v", accepted)
	}
	awaitDownload("101")
	for {
		job := findWorkshopJob(readWorkshopEvent(t, events), "101")
		if job.Current != nil {
			if job.State != "running" || job.Current.ID != "101" || job.Current.Title != "Map 101" || job.Current.DownloadedBytes != 0 || job.Current.TotalBytes != 0 {
				t.Fatalf("unexpected initial progress: %+v", job.Current)
			}
			break
		}
	}
	close(prefix)
	current := findWorkshopJob(readWorkshopEvent(t, events), "101").Current
	if current == nil || current.DownloadedBytes != prefixSize || current.TotalBytes != 0 {
		t.Fatalf("stalled download has unexpected progress: %+v", current)
	}
	stream.Body.Close()

	// Networking is blocked in the worker; enqueue and an endpoint using the operation lock still respond.
	second := enqueue("102", http.StatusAccepted)
	if len(second.Jobs) != 2 || second.Jobs[0].WorkshopID != "102" || second.Jobs[0].State != "queued" || second.Jobs[1].ID != accepted.Jobs[0].ID || second.Jobs[1].State != "running" {
		t.Fatalf("queued snapshot = %+v", second)
	}
	mods := do(http.MethodGet, "/api/mods", "", true)
	var modStatus struct {
		Mods    []modItem `json:"mods"`
		Pending bool      `json:"pending_restart"`
	}
	err := json.NewDecoder(mods.Body).Decode(&modStatus)
	mods.Body.Close()
	if err != nil || mods.StatusCode != http.StatusOK || modStatus.Mods == nil || len(modStatus.Mods) != 0 || modStatus.Pending {
		t.Fatalf("mods during stalled download = %s: %+v (%v)", mods.Status, modStatus, err)
	}
	for id := 103; id <= 101+maxWorkshopPending; id++ {
		enqueue(strconv.Itoa(id), http.StatusAccepted)
	}
	enqueue("000101", http.StatusConflict)
	enqueue("000102", http.StatusConflict)
	enqueue("999", http.StatusTooManyRequests)

	close(release)
	awaitDownload("102")
	awaitDownload("103")
	stream, events = watch()
	reconnected := readWorkshopEvent(t, events)
	if len(reconnected.Jobs) != maxWorkshopPending+1 || reconnected.Jobs[0].WorkshopID != strconv.Itoa(101+maxWorkshopPending) {
		t.Fatalf("reconnected stream order: %+v", reconnected)
	}
	for _, original := range []workshopJob{accepted.Jobs[0], second.Jobs[0]} {
		completed := findWorkshopJob(reconnected, original.WorkshopID)
		if completed.ID != original.ID || completed.State != "complete" || completed.Current != nil || completed.Total != 1 || completed.Finished != 1 || len(completed.Items) != 1 || completed.Items[0].Status != "installed" {
			t.Fatalf("unexpected completed job on reconnect: %+v", completed)
		}
		got, err := os.ReadFile(filepath.Join(modsDir, "addons", "workshop-"+completed.WorkshopID+".vpk"))
		if err != nil || !bytes.Equal(got, vpk) {
			t.Fatalf("installed VPK %s: %x (%v)", completed.WorkshopID, got, err)
		}
	}
	for snapshot := reconnected; ; snapshot = readWorkshopEvent(t, events) {
		job := findWorkshopJob(snapshot, "103")
		if job.Current != nil && job.Current.DownloadedBytes == prefixSize {
			if job.Current.TotalBytes != int64(len(vpk)) {
				t.Fatalf("known-length download has unexpected progress: %+v", job.Current)
			}
			break
		}
	}

	cancel()
	select {
	case <-p.workshop.done:
	case <-ctx.Done():
		t.Fatalf("download worker did not stop: %v", ctx.Err())
	}
	for events.Scan() {
	}
	if events.Err() != nil || ctx.Err() != nil {
		t.Fatalf("SSE did not close cleanly on shutdown: %v (%v)", events.Err(), ctx.Err())
	}
	stream.Body.Close()
	if _, err := os.Stat(filepath.Join(modsDir, "addons", "workshop-103.vpk")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled VPK status: %v", err)
	}
	if temps, err := filepath.Glob(filepath.Join(modsDir, "addons", ".workshop-*.tmp")); err != nil || len(temps) != 0 {
		t.Fatalf("temporary files after shutdown: %v (%v)", temps, err)
	}
	res := do(http.MethodGet, "/api/workshop", "", true)
	defer res.Body.Close()
	var final workshopSnapshot
	if err := json.NewDecoder(res.Body).Decode(&final); err != nil || len(final.Jobs) != maxWorkshopHistory || final.Jobs[len(final.Jobs)-1].WorkshopID != "102" {
		t.Fatalf("terminal history = %+v (%v)", final, err)
	}
	if cancelled := findWorkshopJob(final, "103"); cancelled.State != "failed" || cancelled.Current != nil || cancelled.Error == "" {
		t.Fatalf("cancelled job = %+v", cancelled)
	}
}

type workshopGatedReader struct {
	ctx  context.Context
	gate <-chan struct{}
	body io.Reader
}

func (r workshopGatedReader) Read(p []byte) (int, error) {
	select {
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	case <-r.gate:
		return r.body.Read(p)
	}
}

func readWorkshopEvent(t *testing.T, scanner *bufio.Scanner) workshopSnapshot {
	t.Helper()
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if line != "event: snapshot" || !scanner.Scan() {
			t.Fatalf("invalid snapshot event: %q (%v)", line, scanner.Err())
		}
		data, ok := strings.CutPrefix(scanner.Text(), "data: ")
		var snapshot workshopSnapshot
		if err := json.Unmarshal([]byte(data), &snapshot); !ok || err != nil || !scanner.Scan() || scanner.Text() != "" {
			t.Fatalf("invalid snapshot data: %q (%v)", data, err)
		}
		return snapshot
	}
	t.Fatalf("SSE closed before snapshot: %v", scanner.Err())
	return workshopSnapshot{}
}

func findWorkshopJob(snapshot workshopSnapshot, id string) workshopJob {
	for _, job := range snapshot.Jobs {
		if job.WorkshopID == id {
			return job
		}
	}
	return workshopJob{}
}
