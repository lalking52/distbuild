//go:build !solution

package dist

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/api"
	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/build"
	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/filecache"
	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/scheduler"
	"go.uber.org/zap"
)

type jobState struct {
	job     build.Job
	done    bool
	waiting bool
}

type buildState struct {
	id         build.ID
	graph      build.Graph
	missing    []build.ID
	uploadDone bool

	jobs      map[build.ID]*jobState
	remaining int
	failed    bool
	finished  bool

	updates chan *api.StatusUpdate
}

type Coordinator struct {
	log       *zap.Logger
	fileCache *filecache.Cache
	sched     *scheduler.Scheduler
	mux       *http.ServeMux

	mu       sync.Mutex
	builds   map[build.ID]*buildState
	jobCache map[build.ID]*api.JobResult

	ctx    context.Context
	cancel context.CancelFunc
}

var defaultConfig = scheduler.Config{
	CacheTimeout: time.Millisecond * 10,
	DepsTimeout:  time.Millisecond * 100,
}

func NewCoordinator(
	log *zap.Logger,
	fileCache *filecache.Cache,
) *Coordinator {
	ctx, cancel := context.WithCancel(context.Background())

	sched := scheduler.NewScheduler(log.Named("scheduler"), defaultConfig, time.After)

	c := &Coordinator{
		log:       log,
		fileCache: fileCache,
		sched:     sched,
		mux:       http.NewServeMux(),
		builds:    make(map[build.ID]*buildState),
		jobCache:  make(map[build.ID]*api.JobResult),
		ctx:       ctx,
		cancel:    cancel,
	}

	api.NewBuildService(log, c).Register(c.mux)
	api.NewHeartbeatHandler(log, c).Register(c.mux)
	filecache.NewHandler(log, fileCache).Register(c.mux)

	return c
}

func (c *Coordinator) Stop() {
	c.cancel()
	c.sched.Stop()
}

func (c *Coordinator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mux.ServeHTTP(w, r)
}

func (c *Coordinator) newBuild(g build.Graph) *buildState {
	bs := &buildState{
		id:         build.NewID(),
		graph:      g,
		jobs:       make(map[build.ID]*jobState),
		remaining:  len(g.Jobs),
		updates:    make(chan *api.StatusUpdate, 16),
		missing:    nil,
		uploadDone: false,
	}

	for _, j := range g.Jobs {
		bs.jobs[j.ID] = &jobState{job: j}
	}

	for id := range g.SourceFiles {
		if _, unlock, err := c.fileCache.Get(id); err == nil {
			unlock()
		} else {
			bs.missing = append(bs.missing, id)
		}
	}

	c.builds[bs.id] = bs

	return bs
}

func copyResult(res *api.JobResult) *api.JobResult {
	r := *res
	r.Stdout = append([]byte(nil), res.Stdout...)
	r.Stderr = append([]byte(nil), res.Stderr...)

	return &r
}

func (c *Coordinator) StartBuild(
	ctx context.Context,
	request *api.BuildRequest,
	w api.StatusWriter,
) error {
	c.mu.Lock()
	bs := c.newBuild(request.Graph)
	c.mu.Unlock()

	if err := w.Started(&api.BuildStarted{ID: bs.id, MissingFiles: bs.missing}); err != nil {
		return err
	}

	for {
		select {
		case upd := <-bs.updates:
			if upd == nil {
				return nil
			}

			if err := w.Updated(upd); err != nil {
				return err
			}

			if upd.BuildFinished != nil || upd.BuildFailed != nil {
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		case <-c.ctx.Done():
			return context.Canceled
		}
	}
}

func (c *Coordinator) scheduleReadyLocked(bs *buildState) bool {
	if bs.failed || bs.finished || !bs.uploadDone {
		return false
	}

	changed := false

	for id, js := range bs.jobs {
		if js.done || js.waiting {
			continue
		}

		if res, ok := c.jobCache[id]; ok {
			r := copyResult(res)
			js.done = true
			bs.remaining--
			c.sendUpdate(bs, &api.StatusUpdate{JobFinished: r})

			if bs.remaining == 0 && !bs.finished {
				bs.finished = true
				c.sendUpdate(bs, &api.StatusUpdate{BuildFinished: &api.BuildFinished{}})
				delete(c.builds, bs.id)
			}

			changed = true

			continue
		}

		ready := true
		art := map[build.ID]api.WorkerID{}

		for _, dep := range js.job.Deps {
			dj := bs.jobs[dep]
			if dj == nil || !dj.done {
				ready = false
				break
			}

			if w, ok := c.sched.LocateArtifact(dep); ok {
				art[dep] = w
			} else {
				ready = false
				break
			}
		}

		if !ready {
			continue
		}

		spec := &api.JobSpec{
			SourceFiles: bs.graph.SourceFiles,
			Artifacts:   art,
			Job:         js.job,
		}

		p := c.sched.ScheduleJob(spec)

		js.waiting = true
		go c.waitJob(bs, js, p)
	}

	return changed
}

func (c *Coordinator) sendUpdate(bs *buildState, upd *api.StatusUpdate) {
	select {
	case bs.updates <- upd:
	default:
		bs.updates <- upd
	}
}

func (c *Coordinator) waitJob(bs *buildState, js *jobState, p *scheduler.PendingJob) {
	<-p.Finished

	res := p.Result
	if res == nil {
		res = &api.JobResult{ID: js.job.ID, Error: new(string)}
	}

	r := copyResult(res)

	c.mu.Lock()

	if r.ExitCode == 0 && r.Error == nil {
		c.jobCache[js.job.ID] = r
	}

	js.waiting = false
	needSchedule := c.finishJobLocked(bs, r)
	c.mu.Unlock()

	if needSchedule {
		c.scheduleReady(bs)
	}
}

func (c *Coordinator) finishJobLocked(bs *buildState, res *api.JobResult) bool {
	js := bs.jobs[res.ID]
	if js == nil || js.done {
		return false
	}

	js.done = true
	bs.remaining--

	c.sendUpdate(bs, &api.StatusUpdate{JobFinished: res})

	if res.ExitCode != 0 || res.Error != nil {
		if !bs.failed && !bs.finished {
			bs.failed = true

			errStr := ""
			if res.Error != nil {
				errStr = *res.Error
			} else {
				errStr = fmt.Sprintf("exit code %d", res.ExitCode)
			}

			c.sendUpdate(bs, &api.StatusUpdate{BuildFailed: &api.BuildFailed{Error: errStr}})
		}

		return false
	}

	if bs.remaining == 0 && !bs.finished {
		bs.finished = true
		c.sendUpdate(bs, &api.StatusUpdate{BuildFinished: &api.BuildFinished{}})
		delete(c.builds, bs.id)

		return false
	}

	return true
}

func (c *Coordinator) scheduleReady(bs *buildState) {

	for {
		c.mu.Lock()
		changed := c.scheduleReadyLocked(bs)
		c.mu.Unlock()

		if !changed {
			return
		}
	}
}

func (c *Coordinator) SignalBuild(
	_ context.Context,
	buildID build.ID,
	signal *api.SignalRequest,
) (*api.SignalResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	bs, ok := c.builds[buildID]
	if !ok {
		return nil, fmt.Errorf("unknown build")
	}

	if signal.UploadDone != nil {
		bs.uploadDone = true
		c.scheduleReadyLocked(bs)
	}

	return &api.SignalResponse{}, nil
}

func (c *Coordinator) Heartbeat(
	ctx context.Context,
	req *api.HeartbeatRequest,
) (*api.HeartbeatResponse, error) {
	for _, res := range req.FinishedJob {
		r := res
		c.sched.OnJobComplete(req.WorkerID, r.ID, &r)
	}

	for _, id := range req.AddedArtifacts {
		c.sched.OnJobComplete(req.WorkerID, id, &api.JobResult{ID: id})
	}

	jobs := map[build.ID]api.JobSpec{}

	for i := 0; i < req.FreeSlots; i++ {
		p := c.sched.PickJob(ctx, req.WorkerID)
		if p == nil {
			break
		}

		jobs[p.Job.ID] = *p.Job
	}

	return &api.HeartbeatResponse{JobsToRun: jobs}, nil
}
