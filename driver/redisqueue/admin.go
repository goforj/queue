package redisqueue

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/gomodule/redigo/redis"
	"goforj.dev/queue"
)

var _ queue.QueueAdmin = (*store)(nil)
var _ queue.QueueController = (*store)(nil)
var _ queue.StatsProvider = (*store)(nil)

// edit verifies the current state inside Redis before changing a job.
func (s *store) edit(ctx context.Context, name, op, id string) error {
	target, err := s.lookup(name)
	if err != nil {
		return err
	}
	result, err := redis.Int(target.run(ctx, control, registryKey, op, id, target.limit, target.name))
	if err != nil {
		return err
	}
	switch result {
	case 0:
		return fmt.Errorf("job %q not found on %q", id, name)
	case -1:
		return fmt.Errorf("cannot %s job %q in current state", op, id)
	}
	if op == "resume" || op == "retry" {
		s.group.signal()
	}
	return nil
}

// Pause stops new reservations while active jobs retain their leases.
func (s *store) Pause(ctx context.Context, name string) error { return s.edit(ctx, name, "pause", "") }

// Resume makes delayed and previously paused work eligible again.
func (s *store) Resume(ctx context.Context, name string) error {
	return s.edit(ctx, name, "resume", "")
}

// RetryJob promotes delayed, retrying or archived jobs without changing their identity.
func (s *store) RetryJob(ctx context.Context, name, id string) error {
	return s.edit(ctx, name, "retry", id)
}

// CancelJob revokes the lease and archives the payload. Workers detect revocation on renewal.
func (s *store) CancelJob(ctx context.Context, id string) error {
	encoded, _, ok := strings.Cut(id, ":")
	name, err := hex.DecodeString(encoded)
	if !ok || err != nil || len(name) == 0 {
		return errors.New("invalid job ID")
	}
	return s.edit(ctx, string(name), "cancel", id)
}

// DeleteJob refuses to delete active work.
func (s *store) DeleteJob(ctx context.Context, name, id string) error {
	return s.edit(ctx, name, "delete", id)
}

// ClearQueue removes outstanding work while retaining history, pause state and TTL claims.
func (s *store) ClearQueue(ctx context.Context, name string) error {
	return s.edit(ctx, name, "clear", "")
}

// ListJobs reads the count and requested page in one consistent Redis operation.
func (s *store) ListJobs(ctx context.Context, o queue.ListJobsOptions) (queue.ListJobsResult, error) {
	var out queue.ListJobsResult
	target, err := s.lookup(o.Queue)
	if err != nil {
		return out, err
	}
	o = o.Normalize()
	switch o.State {
	case queue.JobStateCompleted:
		return out, nil
	case queue.JobStateActive, queue.JobStateScheduled, queue.JobStateRetry, queue.JobStatePending, queue.JobStateArchived:
	default:
		return out, fmt.Errorf("unknown state %q", o.State)
	}
	if o.Page > int(^uint(0)>>1)/o.PageSize {
		return out, errors.New("page offset overflow")
	}
	start := (o.Page - 1) * o.PageSize
	rows, err := redis.Values(target.run(ctx, list, string(o.State), start, start+o.PageSize-1))
	if err != nil {
		return out, err
	}
	rows, err = redis.Scan(rows, &out.Total)
	if err != nil {
		return out, err
	}
	for _, raw := range rows {
		values, err := redis.Values(raw, nil)
		if err != nil {
			return out, err
		}
		row := queue.JobSnapshot{State: o.State, Queue: target.name}
		var body []byte
		var at int64
		if _, err = redis.Scan(values, &row.ID, &body, &row.Attempt, &row.LastError, &at); err != nil {
			return out, err
		}
		var e envelope
		if err = json.Unmarshal(body, &e); err != nil {
			return out, err
		}
		row.Type, row.Payload, row.MaxRetry = e.Kind, string(e.Data), e.Retries
		if o.State == queue.JobStateScheduled || o.State == queue.JobStateRetry {
			next := time.UnixMilli(at)
			row.NextProcessAt = &next
		}
		out.Jobs = append(out.Jobs, row)
	}
	return out, nil
}

type report struct {
	minute   int64
	counters queue.QueueCounters
	windows  queue.QueueThroughput
	points   []queue.QueueHistoryPoint
}

// readReport uses Redis time for rolling windows, including across worker clock skew.
func (s *store) readReport(ctx context.Context, minutes int64) (report, error) {
	var r report
	values, err := redis.Values(s.run(ctx, snapshot))
	if err != nil {
		return r, err
	}
	c := &r.counters
	var now int64
	rest, err := redis.Scan(values, &c.Pending, &c.Active, &c.Scheduled, &c.Retry, &c.Archived, &c.Paused, &now)
	if err != nil {
		return r, err
	}
	r.minute = now
	rows, err := redis.ByteSlices(rest[0], nil)
	if err != nil {
		return r, err
	}
	for _, row := range rows {
		var a [3]int64
		if err := json.Unmarshal(row, &a); err != nil {
			return r, err
		}
		age := now - a[0]
		if age < 0 || age >= 10080 {
			continue
		}
		if age < minutes {
			r.points = append(r.points, queue.QueueHistoryPoint{At: time.Unix(a[0]*60, 0).UTC(), Processed: a[1], Failed: a[2]})
		}
		add := func(w *queue.ThroughputWindow) { w.Processed += a[1]; w.Failed += a[2] }
		if age < 60 {
			add(&r.windows.Hour)
		}
		if age < 1440 {
			add(&r.windows.Day)
		}
		add(&r.windows.Week)
	}
	c.Processed, c.Failed = r.windows.Day.Processed, r.windows.Day.Failed
	return r, nil
}

// Stats includes each physical queue even when it has no pending jobs.
func (s *store) Stats(ctx context.Context) (queue.StatsSnapshot, error) {
	out := queue.StatsSnapshot{ByQueue: map[string]queue.QueueCounters{}, ThroughputByQueue: map[string]queue.QueueThroughput{}}

	c, err := s.pool.GetContext(ctx)
	if err != nil {
		return out, err
	}
	names, err := redis.Strings(redis.DoContext(c, ctx, "SMEMBERS", registryKey))
	c.Close()
	if err != nil {
		return out, err
	}
	targets := maps.Clone(s.group.byName)
	for _, name := range names {
		target, err := s.lookup(name)
		if err != nil {
			return out, err
		}
		targets[name] = target
	}
	for name, target := range targets {
		r, err := target.readReport(ctx, 0)
		if err != nil {
			return queue.StatsSnapshot{}, err
		}
		out.ByQueue[name] = r.counters
		out.ThroughputByQueue[name] = r.windows
	}
	return out, nil
}

// History returns chronological minute buckets with observed activity.
func (s *store) History(ctx context.Context, name string, window queue.QueueHistoryWindow) ([]queue.QueueHistoryPoint, error) {
	target, err := s.lookup(name)
	if err != nil {
		return nil, err
	}
	minutes := int64(60)
	switch window {
	case "", queue.QueueHistoryHour:
	case queue.QueueHistoryDay:
		minutes = 1440
	case queue.QueueHistoryWeek:
		minutes = 10080
	default:
		return nil, fmt.Errorf("unknown history window %q", window)
	}
	r, err := target.readReport(ctx, minutes)
	if err != nil {
		return nil, err
	}
	if len(r.points) == 0 {
		r.points = append(r.points, queue.QueueHistoryPoint{At: time.Unix(r.minute*60, 0).UTC()})
	}
	slices.SortFunc(r.points, func(a, b queue.QueueHistoryPoint) int { return a.At.Compare(b.At) })
	return r.points, nil
}
