//go:build !solution

package scheduler

import (
	"context"
	"sync"
	"time"

	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/api"
	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/build"
	"go.uber.org/zap"
)

type PendingJob struct {
	Job      *api.JobSpec
	Finished chan struct{}
	Result   *api.JobResult
}

type Config struct {
	CacheTimeout time.Duration
	DepsTimeout  time.Duration
}

type Scheduler struct {
	l         *zap.Logger
	cfg       Config
	timeAfter func(d time.Duration) <-chan time.Time

	mu        sync.Mutex
	q         []*PendingJob
	jobs      map[build.ID]*PendingJob
	done      map[build.ID]bool
	artifacts map[build.ID]api.WorkerID
	closed    bool
}

func NewScheduler(
	l *zap.Logger,
	config Config,
	timeAfter func(d time.Duration) <-chan time.Time,
) *Scheduler {
	return &Scheduler{
		l:         l,
		cfg:       config,
		timeAfter: timeAfter,
		jobs:      make(map[build.ID]*PendingJob),
		done:      make(map[build.ID]bool),
		artifacts: make(map[build.ID]api.WorkerID),
	}
}

func (c *Scheduler) LocateArtifact(id build.ID) (api.WorkerID, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	w, ok := c.artifacts[id]

	return w, ok
}

func (c *Scheduler) OnJobComplete(workerID api.WorkerID, jobID build.ID, res *api.JobResult) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.artifacts[jobID] = workerID

	p, ok := c.jobs[jobID]
	if !ok {
		return false
	}

	if c.done[jobID] {
		return true
	}

	p.Result = res
	close(p.Finished)

	c.done[jobID] = true
	delete(c.jobs, jobID)

	return true
}

func (c *Scheduler) ScheduleJob(job *api.JobSpec) *PendingJob {
	c.mu.Lock()
	defer c.mu.Unlock()

	if p, ok := c.jobs[job.ID]; ok {
		return p
	}

	p := &PendingJob{
		Job:      job,
		Finished: make(chan struct{}),
	}

	c.jobs[job.ID] = p
	c.q = append(c.q, p)

	return p
}

func (c *Scheduler) PickJob(ctx context.Context, _ api.WorkerID) *PendingJob {
	for {
		c.mu.Lock()

		if len(c.q) > 0 {
			p := c.q[0]
			c.q = c.q[1:]
			c.mu.Unlock()

			return p
		}

		if c.closed {
			c.mu.Unlock()
			return nil
		}

		c.mu.Unlock()

		select {
		case <-ctx.Done():
			return nil
		case <-c.timeAfter(time.Millisecond * 10):
		}
	}
}

func (c *Scheduler) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.closed = true
}
