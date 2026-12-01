package panel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxWorkshopPending       = 16
	maxWorkshopHistory       = 16
	workshopProgressInterval = 200 * time.Millisecond
	workshopKeepalive        = 10 * time.Second
	workshopWriteTimeout     = 4 * time.Second
)

type workshopItemResult struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

type workshopItemProgress struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	DownloadedBytes int64  `json:"downloaded_bytes"`
	TotalBytes      int64  `json:"total_bytes"`
}

type workshopJob struct {
	ID         string                `json:"id"`
	WorkshopID string                `json:"workshop_id"`
	Title      string                `json:"title,omitempty"`
	State      string                `json:"state"`
	Total      int                   `json:"total"`
	Finished   int                   `json:"finished"`
	Items      []workshopItemResult  `json:"items"`
	Error      string                `json:"error,omitempty"`
	Current    *workshopItemProgress `json:"current,omitempty"`
}

type workshopSnapshot struct {
	Jobs []workshopJob `json:"jobs"`
}

type workshopService struct {
	mu       sync.Mutex
	jobs     []*workshopJob // Oldest first, with terminal jobs before active/queued jobs.
	terminal int
	nextID   uint64
	changed  chan struct{}
	wake     chan struct{}
	done     chan struct{}
	wg       sync.WaitGroup

	apiBase  string
	client   *http.Client
	dlClient *http.Client

	downloaded atomic.Int64
	copyBuffer []byte // Used only by the download worker.
}

func (p *panel) startWorkshopWorker() {
	s := &p.workshop
	s.initClients()
	p.initWorkshopTitles()
	s.jobs = make([]*workshopJob, 0, maxWorkshopHistory+maxWorkshopPending+1)
	s.wake = make(chan struct{}, 1)
	s.done = make(chan struct{})
	go p.workshopWorker()
}

func (s *workshopService) wait() {
	<-s.done
	s.wg.Wait()
}

func (p *panel) workshopWorker() {
	s := &p.workshop
	defer close(s.done)
	for {
		s.mu.Lock()
		if p.ctx.Err() != nil {
			for s.terminal < len(s.jobs) {
				s.finishLocked("failed", "workshop download cancelled")
			}
			s.publishLocked()
			s.mu.Unlock()
			return
		}
		if s.terminal == len(s.jobs) {
			s.mu.Unlock()
			select {
			case <-p.ctx.Done():
			case <-s.wake:
			}
			continue
		}
		job := s.jobs[s.terminal]
		job.State = "running"
		s.publishLocked()
		s.mu.Unlock()

		state, message := p.runWorkshopJob(job)
		s.mu.Lock()
		s.finishLocked(state, message)
		s.publishLocked()
		s.mu.Unlock()
	}
}

func (s *workshopService) finishLocked(state, message string) {
	job := s.jobs[s.terminal]
	job.State, job.Error = state, message
	if s.terminal < maxWorkshopHistory {
		s.terminal++
		return
	}
	copy(s.jobs, s.jobs[1:])
	last := len(s.jobs) - 1
	s.jobs[last] = nil
	s.jobs = s.jobs[:last]
}

func (s *workshopService) publishLocked() {
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
}

func (s *workshopService) currentBytesLocked() int64 {
	if s.terminal < len(s.jobs) && s.jobs[s.terminal].Current != nil {
		return s.downloaded.Load()
	}
	return -1
}

func (s *workshopService) snapshotLocked(downloaded int64) workshopSnapshot {
	jobs := make([]workshopJob, len(s.jobs))
	for i, job := range s.jobs {
		j := *job
		// Results are append-only; an in-flight snapshot can share the completed prefix.
		j.Items = j.Items[:len(j.Items):len(j.Items)]
		if j.Current != nil {
			progress := *j.Current
			progress.DownloadedBytes = downloaded
			j.Current = &progress
		}
		jobs[len(jobs)-1-i] = j
	}
	return workshopSnapshot{Jobs: jobs}
}

func (s *workshopService) snapshot() workshopSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked(s.currentBytesLocked())
}

func (s *workshopService) streamSnapshot(changed <-chan struct{}, downloaded int64) (workshopSnapshot, <-chan struct{}, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.changed == nil {
		s.changed = make(chan struct{})
	}
	bytes := s.currentBytesLocked()
	if changed == s.changed && downloaded == bytes {
		return workshopSnapshot{}, changed, downloaded
	}
	return s.snapshotLocked(bytes), s.changed, bytes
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
	cached := p.cachedWorkshopTitle(id)
	s := &p.workshop
	s.mu.Lock()
	if s.wake == nil || p.ctx.Err() != nil {
		s.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "server is shutting down")
		return
	}
	pending := 0
	for _, job := range s.jobs[s.terminal:] {
		if job.WorkshopID == id {
			s.mu.Unlock()
			writeError(w, http.StatusConflict, "this Workshop URL is already queued or running")
			return
		}
		if job.State == "queued" {
			pending++
		}
	}
	if pending >= maxWorkshopPending {
		s.mu.Unlock()
		writeError(w, http.StatusTooManyRequests, "the Workshop download queue is full")
		return
	}
	wasBusy := s.terminal < len(s.jobs)
	s.nextID++
	job := &workshopJob{
		ID:         strconv.FormatUint(s.nextID, 10),
		WorkshopID: id,
		Title:      cached,
		State:      "queued",
		Items:      []workshopItemResult{},
	}
	s.jobs = append(s.jobs, job)
	if cached == "" && wasBusy {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			ctx, cancel := context.WithTimeout(p.ctx, workshopAPITimeout)
			defer cancel()
			details, err := s.fetchPublishedDetails(ctx, []string{id})
			if err != nil {
				return
			}
			d, ok := details[id]
			if !ok || d.Result != 1 {
				return
			}
			title := validWorkshopTitle(d.Title)
			if title == "" {
				return
			}
			s.mu.Lock()
			if job.Title == "" && slices.Contains(s.jobs, job) {
				job.Title = title
				s.publishLocked()
			}
			s.mu.Unlock()
		}()
	}
	s.publishLocked()
	snapshot := s.snapshotLocked(s.currentBytesLocked())
	s.mu.Unlock()

	select {
	case s.wake <- struct{}{}:
	default:
	}
	writeJSON(w, http.StatusAccepted, snapshot)
}

func (p *panel) workshopEvents(w http.ResponseWriter, r *http.Request) {
	var appDone <-chan struct{}
	if p.ctx != nil {
		appDone = p.ctx.Done()
	}
	controller := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	encoder := json.NewEncoder(w)
	writeEvent := func(snapshot workshopSnapshot) bool {
		if controller.SetWriteDeadline(time.Now().Add(workshopWriteTimeout)) != nil {
			return false
		}
		if snapshot.Jobs == nil {
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return false
			}
		} else {
			if _, err := io.WriteString(w, "event: snapshot\ndata: "); err != nil {
				return false
			}
			if encoder.Encode(snapshot) != nil {
				return false
			}
			if _, err := io.WriteString(w, "\n"); err != nil {
				return false
			}
		}
		// Bound stalled writes without letting the server's absolute timeout expire while idle.
		return controller.Flush() == nil && controller.SetWriteDeadline(time.Time{}) == nil
	}

	progress := time.NewTicker(workshopProgressInterval)
	defer progress.Stop()
	keepalive := time.NewTicker(workshopKeepalive)
	defer keepalive.Stop()
	var changed <-chan struct{}
	var downloaded int64
	for {
		snapshot, next, bytes := p.workshop.streamSnapshot(changed, downloaded)
		changed, downloaded = next, bytes
		if snapshot.Jobs != nil {
			if !writeEvent(snapshot) {
				return
			}
			if downloaded < 0 {
				progress.Stop()
			} else {
				progress.Reset(workshopProgressInterval)
			}
		}
		select {
		case <-appDone:
			return
		case <-r.Context().Done():
			return
		case <-changed:
		case <-progress.C:
		case <-keepalive.C:
			if !writeEvent(workshopSnapshot{}) {
				return
			}
		}
	}
}
