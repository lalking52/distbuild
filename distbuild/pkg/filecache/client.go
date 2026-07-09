//go:build !solution

package filecache

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/build"
	"go.uber.org/zap"
)

type Client struct {
	l   *zap.Logger
	end string
}

func NewClient(l *zap.Logger, endpoint string) *Client {
	return &Client{l: l, end: strings.TrimRight(endpoint, "/")}
}

func (c *Client) Upload(ctx context.Context, id build.ID, localPath string) error {
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.end+"/file?id="+id.String(), f)
	if err != nil {
		return err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("upload failed: %s", strings.TrimSpace(string(b)))
	}

	return nil
}

func (c *Client) Download(ctx context.Context, localCache *Cache, id build.ID) error {
	if _, unlock, err := localCache.Get(id); err == nil {
		unlock()
		return nil
	}

	w, abort, err := localCache.Write(id)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.end+"/file?id="+id.String(), nil)
	if err != nil {
		_ = abort()
		return err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		_ = abort()
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_ = abort()
		b, _ := io.ReadAll(resp.Body)

		return fmt.Errorf("download failed: %s", strings.TrimSpace(string(b)))
	}

	if _, err := io.Copy(w, resp.Body); err != nil {
		_ = abort()
		return err
	}

	return w.Close()
}
