//go:build !solution

package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/api"
	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/artifact"
	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/build"
	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/filecache"
	"go.uber.org/zap"
)

type Worker struct {
	id     api.WorkerID
	coord  string
	log    *zap.Logger
	cache  *filecache.Cache
	arts   *artifact.Cache
	hb     *api.HeartbeatClient
	files  *filecache.Client
	router *http.ServeMux
}

func New(
	workerID api.WorkerID,
	coordinatorEndpoint string,
	log *zap.Logger,
	fileCache *filecache.Cache,
	artifacts *artifact.Cache,
) *Worker {
	w := &Worker{
		id:     workerID,
		coord:  coordinatorEndpoint,
		log:    log,
		cache:  fileCache,
		arts:   artifacts,
		hb:     api.NewHeartbeatClient(log, coordinatorEndpoint),
		files:  filecache.NewClient(log, coordinatorEndpoint),
		router: http.NewServeMux(),
	}

	artifact.NewHandler(log, artifacts).Register(w.router)

	return w
}

func (w *Worker) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	w.router.ServeHTTP(rw, r)
}

func (w *Worker) Run(ctx context.Context) error {
	var (
		running  *api.JobSpec
		finished []api.JobResult
		added    []build.ID
	)

	for {
		req := &api.HeartbeatRequest{
			WorkerID:       w.id,
			RunningJobs:    nil,
			FreeSlots:      1,
			FinishedJob:    finished,
			AddedArtifacts: added,
		}

		if running != nil {
			req.RunningJobs = []build.ID{running.ID}
			req.FreeSlots = 0
		}

		finished = nil
		added = nil

		rsp, err := w.hb.Heartbeat(ctx, req)
		if err != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Millisecond * 50):
			}

			continue
		}

		if running == nil && rsp != nil && len(rsp.JobsToRun) > 0 {
			for _, j := range rsp.JobsToRun {
				job := j
				running = &job

				break
			}

			res, add := w.execJob(ctx, running)

			finished = append(finished, *res)
			if res.ExitCode == 0 && res.Error == nil {
				add = append(add, running.ID)
			}

			added = append(added, add...)
			running = nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond * 10):
		}
	}
}

func (w *Worker) prepareSources(ctx context.Context, spec *api.JobSpec, dir string) error {
	for id, name := range spec.SourceFiles {
		path, unlock, err := w.cache.Get(id)
		if err != nil {
			if !errors.Is(err, filecache.ErrNotFound) {
				return err
			}

			if errDl := w.files.Download(ctx, w.cache, id); errDl != nil {
				return errDl
			}

			path, unlock, err = w.cache.Get(id)
			if err != nil {
				return err
			}
		}

		dst := filepath.Join(dir, name)

		err = os.MkdirAll(filepath.Dir(dst), 0o777)
		if err != nil {
			unlock()
			return err
		}

		src, err := os.Open(path)
		if err != nil {
			unlock()
			return err
		}

		dstFile, err := os.Create(dst)
		if err != nil {
			src.Close()
			unlock()

			return err
		}

		_, err = io.Copy(dstFile, src)
		dstFile.Close()
		src.Close()
		unlock()

		if err != nil {
			return err
		}
	}

	return nil
}

func (w *Worker) fetchDeps(
	ctx context.Context,
	spec *api.JobSpec,
) (map[build.ID]string, []func(), []build.ID, error) {
	deps := map[build.ID]string{}

	var (
		unlocks []func()
		added   []build.ID
	)

	for _, dep := range spec.Deps {
		dir, unlock, err := w.arts.Get(dep)
		if err != nil {
			if !errors.Is(err, artifact.ErrNotFound) {
				return nil, nil, nil, err
			}

			loc, ok := spec.Artifacts[dep]
			if !ok {
				return nil, nil, nil, fmt.Errorf("missing artifact location")
			}

			if errDl := artifact.Download(ctx, loc.String(), w.arts, dep); errDl != nil {
				return nil, nil, nil, errDl
			}

			added = append(added, dep)

			dir, unlock, err = w.arts.Get(dep)
			if err != nil {
				return nil, nil, nil, err
			}
		}

		deps[dep] = dir

		unlocks = append(unlocks, unlock)
	}

	return deps, unlocks, added, nil
}

func (w *Worker) execJob(ctx context.Context, spec *api.JobSpec) (*api.JobResult, []build.ID) {
	workDir, err := os.MkdirTemp("", "job")
	if err != nil {
		s := err.Error()
		return &api.JobResult{ID: spec.ID, Error: &s}, nil
	}
	defer os.RemoveAll(workDir)

	srcDir := filepath.Join(workDir, "src")

	err = os.MkdirAll(srcDir, 0o777)
	if err != nil {
		s := err.Error()
		return &api.JobResult{ID: spec.ID, Error: &s}, nil
	}

	err = w.prepareSources(ctx, spec, srcDir)
	if err != nil {
		s := err.Error()
		return &api.JobResult{ID: spec.ID, Error: &s}, nil
	}

	deps, unlocks, added, err := w.fetchDeps(ctx, spec)
	if err != nil {
		s := err.Error()
		return &api.JobResult{ID: spec.ID, Error: &s}, nil
	}

	for _, u := range unlocks {
		defer u()
	}

	outDir, commit, abort, err := w.arts.Create(spec.ID)
	if err != nil {
		s := err.Error()
		return &api.JobResult{ID: spec.ID, Error: &s}, nil
	}

	var stdout, stderr []byte

	exitCode := 0

	for _, cmd := range spec.Cmds {
		rendered, err := cmd.Render(build.JobContext{
			SourceDir: srcDir,
			OutputDir: outDir,
			Deps:      deps,
		})
		if err != nil {
			_ = abort()
			s := err.Error()

			return &api.JobResult{ID: spec.ID, Error: &s}, nil
		}

		if len(rendered.Exec) > 0 {
			c := exec.CommandContext(ctx, rendered.Exec[0], rendered.Exec[1:]...)
			if rendered.WorkingDirectory != "" {
				c.Dir = rendered.WorkingDirectory
			} else {
				c.Dir = srcDir
			}

			if len(rendered.Environ) > 0 {
				c.Env = rendered.Environ
			} else {
				c.Env = os.Environ()
			}

			var outBuf, errBuf bytes.Buffer

			c.Stdout = &outBuf
			c.Stderr = &errBuf

			err := c.Run()

			stdout = append(stdout, outBuf.Bytes()...)
			stderr = append(stderr, errBuf.Bytes()...)

			if err != nil {
				_ = abort()

				exitCode = 1
				if ee, ok := err.(*exec.ExitError); ok {
					exitCode = ee.ExitCode()
				}

				s := err.Error()

				return &api.JobResult{
					ID:       spec.ID,
					Stdout:   stdout,
					Stderr:   stderr,
					ExitCode: exitCode,
					Error:    &s,
				}, added
			}
		} else if rendered.CatOutput != "" {
			if err := os.MkdirAll(filepath.Dir(rendered.CatOutput), 0o777); err != nil {
				_ = abort()
				s := err.Error()

				return &api.JobResult{ID: spec.ID, Error: &s}, added
			}

			if err := os.WriteFile(rendered.CatOutput, []byte(rendered.CatTemplate), 0o666); err != nil {
				_ = abort()
				s := err.Error()

				return &api.JobResult{ID: spec.ID, Error: &s}, added
			}
		}
	}

	if err := commit(); err != nil {
		s := err.Error()
		return &api.JobResult{ID: spec.ID, Error: &s}, added
	}

	return &api.JobResult{
		ID:       spec.ID,
		Stdout:   stdout,
		Stderr:   stderr,
		ExitCode: exitCode,
	}, added
}
