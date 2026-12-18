package database

import (
	"context"
	"database/sql"
	"log"
	"time"
)

type tokenActivity struct {
	ownerID  string
	lastUsed int64
	lastSeen int64
}

type rateLimitActivity struct {
	count       int
	previous    int
	windowStart int64
	updatedAt   int64
}

func (s *SQLiteDB) startActivityFlusher() {
	if s.driver != "sqlite" {
		return
	}
	s.activityMu.Lock()
	if s.activity != nil {
		s.activityMu.Unlock()
		return
	}
	s.activity = make(map[int64]tokenActivity)
	s.rateLimits = make(map[string]rateLimitActivity)
	s.rateDirty = make(map[string]rateLimitActivity)
	s.activityStop = make(chan struct{})
	s.activityDone = make(chan struct{})
	stop, done := s.activityStop, s.activityDone
	s.activityMu.Unlock()
	go func() {
		defer close(done)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				s.flushHotState()
			case <-stop:
				s.flushHotState()
				return
			}
		}
	}()
}

func (s *SQLiteDB) getRateLimitActivity(key string) (rateLimitActivity, bool, error) {
	s.rateMu.Lock()
	entry, ok := s.rateLimits[key]
	s.rateMu.Unlock()
	if ok {
		return entry, true, nil
	}
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var loaded rateLimitActivity
	err := s.readDB.QueryRowContext(ctx, `SELECT count, prev_count, window_start, updated_at FROM rate_limits WHERE key = ?`, key).Scan(&loaded.count, &loaded.previous, &loaded.windowStart, &loaded.updatedAt)
	if err != nil && err != sql.ErrNoRows {
		return rateLimitActivity{}, false, err
	}
	s.rateMu.Lock()
	if entry, ok = s.rateLimits[key]; !ok {
		if err == nil {
			s.rateLimits[key] = loaded
			entry, ok = loaded, true
		}
	}
	s.rateMu.Unlock()
	return entry, ok, nil
}

func (s *SQLiteDB) flushRateLimits() {
	s.flushHotState()
}

func (s *SQLiteDB) queueTokenActivity(tokenID int64, ownerID string, now time.Time, updateLastUsed bool) {
	if s.driver != "sqlite" {
		return
	}
	s.activityMu.Lock()
	if s.activity == nil || s.activityStop == nil {
		s.activityMu.Unlock()
		return
	}
	activity := s.activity[tokenID]
	activity.ownerID = ownerID
	activity.lastSeen = now.Unix()
	if updateLastUsed && now.Unix() > activity.lastUsed {
		activity.lastUsed = now.Unix()
	}
	s.activity[tokenID] = activity
	s.activityMu.Unlock()
}

func (s *SQLiteDB) flushActivity() {
	s.flushHotState()
}

func (s *SQLiteDB) flushHotState() {
	s.activityMu.Lock()
	pendingActivity := s.activity
	s.activity = make(map[int64]tokenActivity)
	s.activityMu.Unlock()
	s.rateMu.Lock()
	pendingRates := s.rateDirty
	s.rateDirty = make(map[string]rateLimitActivity)
	s.rateMu.Unlock()
	now := time.Now().Unix()
	cleanupDue := now-lastRateLimitCleanup.Load() >= 300
	if cleanupDue {
		lastCleanup := lastRateLimitCleanup.Load()
		cleanupDue = now-lastCleanup >= 300 && lastRateLimitCleanup.CompareAndSwap(lastCleanup, now)
	}
	if len(pendingActivity) == 0 && len(pendingRates) == 0 && !cleanupDue {
		return
	}

	activityEntries := make([]struct {
		id       int64
		activity tokenActivity
	}, 0, len(pendingActivity))
	for id, activity := range pendingActivity {
		activityEntries = append(activityEntries, struct {
			id       int64
			activity tokenActivity
		}{id: id, activity: activity})
	}
	type rateEntry struct {
		key      string
		activity rateLimitActivity
	}
	rateEntries := make([]rateEntry, 0, len(pendingRates))
	for key, activity := range pendingRates {
		rateEntries = append(rateEntries, rateEntry{key: key, activity: activity})
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbWriteTimeout)
	err := s.Write(ctx, func(tx WriteTx) error {
		for _, entry := range activityEntries {
			if entry.activity.lastUsed > 0 {
				if _, err := tx.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = CASE WHEN last_used_at IS NULL OR last_used_at <= ? THEN ? ELSE last_used_at END WHERE id = ?`, entry.activity.lastUsed-60, entry.activity.lastUsed, entry.id); err != nil {
					return err
				}
			}
			if entry.activity.ownerID != "" {
				if _, err := tx.ExecContext(ctx, `UPDATE owners SET last_seen_at = ? WHERE id = ?`, entry.activity.lastSeen, entry.activity.ownerID); err != nil {
					return err
				}
			}
		}
		for _, entry := range rateEntries {
			if _, err := tx.ExecContext(ctx, `INSERT INTO rate_limits(key,count,prev_count,window_start,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(key) DO UPDATE SET count=excluded.count, prev_count=excluded.prev_count, window_start=excluded.window_start, updated_at=excluded.updated_at`, entry.key, entry.activity.count, entry.activity.previous, entry.activity.windowStart, entry.activity.updatedAt); err != nil {
				return err
			}
		}
		if cleanupDue {
			if _, err := tx.ExecContext(ctx, `DELETE FROM rate_limits WHERE rowid IN (SELECT rowid FROM rate_limits WHERE window_start < ? LIMIT 500)`, now-3600); err != nil {
				return err
			}
		}
		return nil
	})
	cancel()
	if err != nil {
		log.Printf("WARN db.hot_activity_flush error=%v", err)
		s.activityMu.Lock()
		for _, entry := range activityEntries {
			current := s.activity[entry.id]
			if current.ownerID == "" {
				current.ownerID = entry.activity.ownerID
			}
			if current.lastUsed < entry.activity.lastUsed {
				current.lastUsed = entry.activity.lastUsed
			}
			if current.lastSeen < entry.activity.lastSeen {
				current.lastSeen = entry.activity.lastSeen
			}
			s.activity[entry.id] = current
		}
		s.activityMu.Unlock()
		s.rateMu.Lock()
		for _, entry := range rateEntries {
			if current := s.rateDirty[entry.key]; current.updatedAt < entry.activity.updatedAt {
				s.rateDirty[entry.key] = entry.activity
			}
		}
		s.rateMu.Unlock()
		return
	}
	if cleanupDue {
		s.rateMu.Lock()
		for key, entry := range s.rateLimits {
			if entry.updatedAt < now-3600 {
				delete(s.rateLimits, key)
				delete(s.rateDirty, key)
			}
		}
		s.rateMu.Unlock()
	}
}

func (s *SQLiteDB) stopActivityFlusher() {
	s.activityMu.Lock()
	stop, done := s.activityStop, s.activityDone
	s.activityMu.Unlock()
	if stop == nil {
		return
	}
	s.activityCloseOnce.Do(func() { close(stop) })
	<-done
	s.activityMu.Lock()
	s.activityStop = nil
	s.activity = nil
	s.activityMu.Unlock()
}
