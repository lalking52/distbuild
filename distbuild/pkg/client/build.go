//go:build !solution

package client

import (
	"context"
	"errors"
	"io"
	"path/filepath"

	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/api"
	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/build"
	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/filecache"
	"go.uber.org/zap"
)

type Client struct {
	l      *zap.Logger
	api    *api.BuildClient
	files  *filecache.Client
	srcDir string
}

func NewClient(
	l *zap.Logger,
	apiEndpoint string,
	sourceDir string,
) *Client {
	return &Client{
		l:      l,
		api:    api.NewBuildClient(l, apiEndpoint),
		files:  filecache.NewClient(l, apiEndpoint),
		srcDir: sourceDir,
	}
}

type BuildListener interface {
	OnJobStdout(jobID build.ID, stdout []byte) error
	OnJobStderr(jobID build.ID, stderr []byte) error

	OnJobFinished(jobID build.ID) error
	OnJobFailed(jobID build.ID, code int, errorStr string) error
}

func (c *Client) Build(ctx context.Context, graph build.Graph, lsn BuildListener) error {
	started, r, err := c.api.StartBuild(ctx, &api.BuildRequest{Graph: graph})
	if err != nil {
		return err
	}
	defer r.Close()

	for _, id := range started.MissingFiles {
		name := graph.SourceFiles[id]

		path := filepath.Join(c.srcDir, name)
		if err := c.files.Upload(ctx, id, path); err != nil {
			return err
		}
	}

	if _, err := c.api.SignalBuild(ctx, started.ID, &api.SignalRequest{UploadDone: &api.UploadDone{}}); err != nil {
		return err
	}

	for {
		upd, err := r.Next()
		if err == io.EOF {
			return nil
		}

		if err != nil {
			return err
		}

		if upd.JobFinished != nil {
			jr := upd.JobFinished
			if len(jr.Stdout) > 0 {
				if err := lsn.OnJobStdout(jr.ID, jr.Stdout); err != nil {
					return err
				}
			}

			if len(jr.Stderr) > 0 {
				if err := lsn.OnJobStderr(jr.ID, jr.Stderr); err != nil {
					return err
				}
			}

			if jr.ExitCode == 0 && jr.Error == nil {
				if err := lsn.OnJobFinished(jr.ID); err != nil {
					return err
				}
			} else {
				code := jr.ExitCode

				errStr := ""
				if jr.Error != nil {
					errStr = *jr.Error
				}

				if err := lsn.OnJobFailed(jr.ID, code, errStr); err != nil {
					return err
				}
			}
		}

		if upd.BuildFailed != nil {
			return errors.New(upd.BuildFailed.Error)
		}

		if upd.BuildFinished != nil {
			return nil
		}
	}
}
