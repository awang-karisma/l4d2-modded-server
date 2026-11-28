package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultSteamAPIBase = "https://api.steampowered.com"
	l4d2AppID           = 550
	maxAPIBodyBytes     = 4 << 20
	maxWorkshopVPKBytes = 2 << 30 // 2 GiB per item
	maxWorkshopJobBytes = 8 << 30 // 8 GiB aggregate per job
	maxCollectionDepth  = 3
	maxCollectionItems  = 64
	workshopJobTimeout  = 30 * time.Minute
	workshopAPITimeout  = 30 * time.Second
	workshopItemTimeout = 15 * time.Minute
)

type workshopItemResult struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

type workshopStatus struct {
	State    string               `json:"state"`
	Total    int                  `json:"total"`
	Finished int                  `json:"finished"`
	Items    []workshopItemResult `json:"items"`
	Error    string               `json:"error,omitempty"`
}

type workshopService struct {
	mu       sync.Mutex
	wg       sync.WaitGroup
	closed   bool
	status   workshopStatus
	apiBase  string
	client   *http.Client
	dlClient *http.Client
}

func (s *workshopService) ensureInit() {
	if s.apiBase == "" {
		s.apiBase = defaultSteamAPIBase
	}
	if s.client == nil {
		s.client = &http.Client{
			Timeout: workshopAPITimeout,
		}
	}
	if s.dlClient == nil {
		s.dlClient = &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				return validateCDNURL(req.URL)
			},
		}
	}
	if s.status.State == "" {
		s.status.State = "idle"
		s.status.Items = make([]workshopItemResult, 0)
	}
}

func (s *workshopService) wait() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *workshopService) snapshot() workshopStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInit()
	out := s.status
	out.Items = make([]workshopItemResult, len(s.status.Items))
	copy(out.Items, s.status.Items)
	return out
}

func (p *panel) workshopStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, p.workshop.snapshot())
}

func (p *panel) workshopStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	id, err := parseWorkshopURL(req.URL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	p.workshop.mu.Lock()
	p.workshop.ensureInit()
	if p.workshop.closed || (p.ctx != nil && p.ctx.Err() != nil) {
		p.workshop.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "server is shutting down")
		return
	}
	if p.workshop.status.State == "running" {
		p.workshop.mu.Unlock()
		writeError(w, http.StatusConflict, "a workshop download is already in progress")
		return
	}
	p.workshop.status = workshopStatus{
		State: "running",
		Items: make([]workshopItemResult, 0),
	}
	snap := workshopStatus{
		State: "running",
		Items: make([]workshopItemResult, 0),
	}
	p.workshop.wg.Add(1)
	p.workshop.mu.Unlock()

	go p.runWorkshopJob(id)
	writeJSON(w, http.StatusAccepted, snap)
}

func canonicalWorkshopID(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 20 {
		return "", false
	}
	for i := range len(raw) {
		if raw[i] < '0' || raw[i] > '9' {
			return "", false
		}
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || n == 0 {
		return "", false
	}
	return strconv.FormatUint(n, 10), true
}

func parseWorkshopURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("workshop URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("invalid workshop URL")
	}
	if u.Scheme != "https" || u.User != nil {
		return "", errors.New("workshop URL must use https://steamcommunity.com")
	}
	host := strings.ToLower(u.Hostname())
	if host != "steamcommunity.com" {
		return "", errors.New("workshop URL host must be steamcommunity.com")
	}
	if port := u.Port(); port != "" && port != "443" {
		return "", errors.New("workshop URL must not specify a non-standard port")
	}
	if u.Path != "/sharedfiles/filedetails" && u.Path != "/sharedfiles/filedetails/" &&
		u.Path != "/workshop/filedetails" && u.Path != "/workshop/filedetails/" {
		return "", errors.New("workshop URL must point to /sharedfiles/filedetails or /workshop/filedetails")
	}
	id, ok := canonicalWorkshopID(u.Query().Get("id"))
	if !ok {
		return "", errors.New("workshop URL is missing a valid positive id")
	}
	return id, nil
}

func validateCDNURL(u *url.URL) error {
	if u == nil || u.Scheme != "https" || u.User != nil {
		return errors.New("invalid CDN URL scheme")
	}
	if port := u.Port(); port != "" && port != "443" {
		return errors.New("invalid CDN URL port")
	}
	switch strings.ToLower(u.Hostname()) {
	case "cdn.steamusercontent.com", "steamusercontent-a.akamaihd.net":
		return nil
	default:
		return fmt.Errorf("disallowed CDN host %q", u.Hostname())
	}
}

type publishedFileDetail struct {
	PublishedFileID string `json:"publishedfileid"`
	Result          int    `json:"result"`
	ConsumerAppID   int    `json:"consumer_app_id"`
	Title           string `json:"title"`
	Filename        string `json:"filename"`
	FileSize        string `json:"file_size"`
	FileURL         string `json:"file_url"`
}

func (s *workshopService) fetchPublishedDetails(ctx context.Context, ids []string) (map[string]publishedFileDetail, error) {
	form := url.Values{}
	form.Set("itemcount", strconv.Itoa(len(ids)))
	for i, id := range ids {
		form.Set(fmt.Sprintf("publishedfileids[%d]", i), id)
	}
	endpoint := strings.TrimRight(s.apiBase, "/") + "/ISteamRemoteStorage/GetPublishedFileDetails/v1/"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, errors.New("failed to reach Steam Workshop API")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Steam Workshop API returned HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Response struct {
			PublishedFileDetails []publishedFileDetail `json:"publishedfiledetails"`
		} `json:"response"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIBodyBytes)).Decode(&payload); err != nil {
		return nil, errors.New("invalid response from Steam Workshop API")
	}
	out := make(map[string]publishedFileDetail, len(payload.Response.PublishedFileDetails))
	for _, d := range payload.Response.PublishedFileDetails {
		if cid, ok := canonicalWorkshopID(d.PublishedFileID); ok {
			d.PublishedFileID = cid
			out[cid] = d
		}
	}
	return out, nil
}

func (s *workshopService) fetchCollectionChildren(ctx context.Context, id string) ([]string, bool, error) {
	form := url.Values{}
	form.Set("collectioncount", "1")
	form.Set("publishedfileids[0]", id)
	endpoint := strings.TrimRight(s.apiBase, "/") + "/ISteamRemoteStorage/GetCollectionDetails/v1/"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, false, errors.New("failed to reach Steam Collection API")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("Steam Collection API returned HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Response struct {
			CollectionDetails []struct {
				PublishedFileID string `json:"publishedfileid"`
				Result          int    `json:"result"`
				Children        []struct {
					PublishedFileID string `json:"publishedfileid"`
				} `json:"children"`
			} `json:"collectiondetails"`
		} `json:"response"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIBodyBytes)).Decode(&payload); err != nil {
		return nil, false, errors.New("invalid response from Steam Collection API")
	}
	for _, c := range payload.Response.CollectionDetails {
		cid, ok := canonicalWorkshopID(c.PublishedFileID)
		if !ok || cid != id || c.Result != 1 || len(c.Children) == 0 {
			continue
		}
		children := make([]string, 0, len(c.Children))
		for _, ch := range c.Children {
			if childID, ok := canonicalWorkshopID(ch.PublishedFileID); ok {
				children = append(children, childID)
			}
		}
		return children, len(children) > 0, nil
	}
	return nil, false, nil
}

func (s *workshopService) resolveItems(ctx context.Context, rootID string) ([]publishedFileDetail, error) {
	seen := make(map[string]bool)
	var resolved []publishedFileDetail

	var walk func(ids []string, depth int) error
	walk = func(ids []string, depth int) error {
		var batch []string
		for _, id := range ids {
			cid, ok := canonicalWorkshopID(id)
			if !ok || seen[cid] {
				continue
			}
			if len(seen) >= maxCollectionItems {
				return fmt.Errorf("collection exceeds maximum of %d items", maxCollectionItems)
			}
			seen[cid] = true
			batch = append(batch, cid)
		}
		if len(batch) == 0 {
			return nil
		}

		details, err := s.fetchPublishedDetails(ctx, batch)
		if err != nil {
			return err
		}

		for _, id := range batch {
			d, ok := details[id]
			if !ok {
				resolved = append(resolved, publishedFileDetail{PublishedFileID: id, Result: 0})
				continue
			}
			isVPK := strings.HasSuffix(strings.ToLower(strings.TrimSpace(d.Filename)), ".vpk")
			if d.Result == 1 && !isVPK && depth < maxCollectionDepth {
				children, isCol, err := s.fetchCollectionChildren(ctx, id)
				if err != nil {
					return err
				}
				if isCol {
					if err := walk(children, depth+1); err != nil {
						return err
					}
					continue
				}
			}
			resolved = append(resolved, d)
		}
		return nil
	}

	if err := walk([]string{rootID}, 0); err != nil {
		return nil, err
	}
	return resolved, nil
}

func (p *panel) runWorkshopJob(rootID string) {
	defer p.workshop.wg.Done()

	baseCtx := p.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	jobCtx, cancel := context.WithTimeout(baseCtx, workshopJobTimeout)
	defer cancel()

	items, err := p.workshop.resolveItems(jobCtx, rootID)
	if err != nil {
		p.workshop.mu.Lock()
		p.workshop.status.State = "failed"
		p.workshop.status.Error = err.Error()
		p.workshop.mu.Unlock()
		return
	}

	p.workshop.mu.Lock()
	p.workshop.status.Total = len(items)
	p.workshop.mu.Unlock()

	var installedCount, skippedCount, failedCount int
	var totalDownloaded int64
	for _, item := range items {
		if jobCtx.Err() != nil {
			break
		}
		res, downloaded := p.processWorkshopItem(jobCtx, item, maxWorkshopJobBytes-totalDownloaded)
		totalDownloaded += downloaded
		switch res.Status {
		case "installed":
			installedCount++
		case "skipped":
			skippedCount++
		default:
			failedCount++
		}
		p.workshop.mu.Lock()
		p.workshop.status.Items = append(p.workshop.status.Items, res)
		p.workshop.status.Finished++
		p.workshop.mu.Unlock()
	}

	p.workshop.mu.Lock()
	defer p.workshop.mu.Unlock()
	if jobCtx.Err() != nil {
		p.workshop.status.State = "failed"
		p.workshop.status.Error = "workshop download cancelled"
		return
	}
	if len(items) == 0 {
		p.workshop.status.State = "failed"
		p.workshop.status.Error = "no downloadable items found"
		return
	}
	if failedCount == 0 {
		p.workshop.status.State = "complete"
	} else if installedCount+skippedCount > 0 {
		p.workshop.status.State = "partial"
	} else {
		p.workshop.status.State = "failed"
	}
}

func checkDestExists(modsRoot, addonsRoot *os.Root, destName string) (string, bool, error) {
	if _, err := addonsRoot.Lstat(destName); err == nil {
		return "Already installed", true, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", false, fmt.Errorf("cannot inspect %s: %w", destName, err)
	}

	disabledRel := filepath.Join("addons", "disabled", destName)
	if _, err := modsRoot.Lstat(disabledRel); err == nil {
		return "Already installed (disabled)", true, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", false, fmt.Errorf("cannot inspect disabled %s: %w", destName, err)
	}
	return "", false, nil
}

func (p *panel) processWorkshopItem(ctx context.Context, item publishedFileDetail, jobRemaining int64) (workshopItemResult, int64) {
	title := strings.TrimSpace(item.Title)
	if title == "" {
		title = "Workshop " + item.PublishedFileID
	}
	fail := func(msg string, downloaded int64) (workshopItemResult, int64) {
		return workshopItemResult{ID: item.PublishedFileID, Title: title, Status: "failed", Message: msg}, downloaded
	}
	skip := func(msg string, downloaded int64) (workshopItemResult, int64) {
		return workshopItemResult{ID: item.PublishedFileID, Title: title, Status: "skipped", Message: msg}, downloaded
	}

	cid, ok := canonicalWorkshopID(item.PublishedFileID)
	if !ok {
		return fail("Invalid Workshop item ID", 0)
	}
	if item.Result != 1 {
		return fail("Item is private, deleted, or unavailable", 0)
	}
	if item.ConsumerAppID != l4d2AppID {
		return fail(fmt.Sprintf("Wrong game (app %d, expected L4D2 %d)", item.ConsumerAppID, l4d2AppID), 0)
	}
	if !strings.HasSuffix(strings.ToLower(strings.TrimSpace(item.Filename)), ".vpk") || item.FileURL == "" {
		return fail("Item does not provide a downloadable .vpk file", 0)
	}

	cdnURL, err := url.Parse(item.FileURL)
	if err != nil {
		return fail("Invalid CDN URL", 0)
	}
	if err := validateCDNURL(cdnURL); err != nil {
		return fail(err.Error(), 0)
	}

	var expectedSize int64
	if item.FileSize != "" {
		sz, err := strconv.ParseInt(item.FileSize, 10, 64)
		if err != nil || sz <= 0 {
			return fail("Invalid item file size metadata", 0)
		}
		if sz > maxWorkshopVPKBytes {
			return fail("File exceeds 2 GiB size limit", 0)
		}
		if sz > jobRemaining {
			return fail("Job download size limit (8 GiB) reached", 0)
		}
		expectedSize = sz
	}
	if jobRemaining <= 0 {
		return fail("Job download size limit (8 GiB) reached", 0)
	}

	modsRoot, err := os.OpenRoot(p.modsDir)
	if err != nil {
		return fail("Cannot open mods directory", 0)
	}
	defer modsRoot.Close()

	if err := modsRoot.Mkdir("addons", 0755); err != nil && !errors.Is(err, fs.ErrExist) {
		return fail("Could not prepare addons directory", 0)
	}
	addonsRoot, err := modsRoot.OpenRoot("addons")
	if err != nil {
		return fail("Invalid addons directory", 0)
	}
	defer addonsRoot.Close()

	destName := "workshop-" + cid + ".vpk"
	if msg, exists, err := checkDestExists(modsRoot, addonsRoot, destName); err != nil {
		return fail("Failed to check existing addons", 0)
	} else if exists {
		return skip(msg, 0)
	}

	tmpName := ".workshop-" + cid + "-" + rand.Text() + ".tmp"
	tmpFile, err := addonsRoot.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return fail("Could not create temporary file", 0)
	}
	cleanupTmp := true
	defer func() {
		_ = tmpFile.Close()
		if cleanupTmp {
			_ = addonsRoot.Remove(tmpName)
		}
	}()

	itemLimit := int64(maxWorkshopVPKBytes)
	if jobRemaining < itemLimit {
		itemLimit = jobRemaining
	}

	dlCtx, cancel := context.WithTimeout(ctx, workshopItemTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, cdnURL.String(), nil)
	if err != nil {
		return fail("Failed to build download request", 0)
	}
	resp, err := p.workshop.dlClient.Do(req)
	if err != nil {
		return fail("Download failed", 0)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Sprintf("CDN returned HTTP %d", resp.StatusCode), 0)
	}
	if resp.ContentLength > 0 {
		if resp.ContentLength > maxWorkshopVPKBytes {
			return fail("File exceeds 2 GiB size limit", 0)
		}
		if resp.ContentLength > jobRemaining {
			return fail("Job download size limit (8 GiB) reached", 0)
		}
		if expectedSize > 0 && resp.ContentLength != expectedSize {
			return fail("CDN response size mismatch", 0)
		}
	}

	n, err := io.Copy(tmpFile, io.LimitReader(resp.Body, itemLimit+1))
	if err != nil {
		return fail("Download interrupted", n)
	}
	if n > maxWorkshopVPKBytes {
		return fail("File exceeds 2 GiB size limit", n)
	}
	if n > jobRemaining {
		return fail("Job download size limit (8 GiB) reached", n)
	}
	if expectedSize > 0 && n != expectedSize {
		return fail("Downloaded file size mismatch", n)
	}

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		return fail("Failed to read downloaded file", n)
	}
	if _, err := vpkMaps(tmpFile); err != nil {
		return fail("Downloaded file is not a valid VPK archive", n)
	}
	if err := tmpFile.Close(); err != nil {
		return fail("Failed to finalize temporary file", n)
	}

	if !p.acquire(ctx) {
		return fail("Cancelled before install", n)
	}
	defer p.release()

	if msg, exists, err := checkDestExists(modsRoot, addonsRoot, destName); err != nil {
		return fail("Failed to check existing addons", n)
	} else if exists {
		return skip(msg, n)
	}
	if err := addonsRoot.Chmod(tmpName, 0644); err != nil {
		return fail("Failed to set file permissions", n)
	}
	if err := addonsRoot.Link(tmpName, destName); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return skip("Already installed", n)
		}
		return fail("Failed to publish VPK file", n)
	}
	_ = addonsRoot.Remove(tmpName)
	cleanupTmp = false
	p.pending = true

	return workshopItemResult{
		ID:      cid,
		Title:   title,
		Status:  "installed",
		Message: "Installed as " + destName,
	}, n
}
