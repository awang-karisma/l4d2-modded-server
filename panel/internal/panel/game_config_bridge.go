package panel

import "context"

func runtimeConfigValues(cfg gameConfigSnapshot) map[string]string {
	values := make(map[string]string)
	for _, entry := range gameConfigRegistry {
		if entry.runtime {
			values[entry.key] = cfg.Values[entry.key]
		}
	}
	return values
}
func (s *supervisor) queueConfig(keys map[string]bool) {
	if len(keys) == 0 {
		return
	}
	s.mu.Lock()
	child := s.child
	s.mu.Unlock()
	if child == nil {
		return
	}
	b := child.bridge
	b.mu.Lock()
	if b.queued == nil {
		b.queued = map[string]bool{}
	}
	for key := range keys {
		b.queued[key] = true
	}
	b.mu.Unlock()
	s.kickConfigQueue(child)
}
func (s *supervisor) kickConfigQueue(child *gameProcess) {
	b := child.bridge
	b.mu.Lock()
	if !b.ready || b.applying > 0 || b.workerRunning || len(b.queued) == 0 {
		b.mu.Unlock()
		return
	}
	b.workerRunning = true
	b.mu.Unlock()
	go func() {
		b.op.Lock()
		defer b.op.Unlock()
		for {
			b.mu.Lock()
			keys := b.queued
			b.queued = nil
			if len(keys) == 0 {
				b.workerRunning = false
				b.mu.Unlock()
				return
			}
			b.mu.Unlock()
			cfg, err := resolveGameConfig(context.Background(), s.stats.db, nil)
			if err == nil {
				values := map[string]string{}
				for key := range keys {
					if entry, ok := gameEntry(key); ok && entry.runtime {
						values[key] = cfg.Values[key]
					}
				}
				err = s.pushValues(child, values)
			}
			b.mu.Lock()
			if err != nil {
				b.lastError = err.Error()
			}
			b.mu.Unlock()
		}
	}()
}
