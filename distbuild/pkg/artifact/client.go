//go:build !solution

package artifact

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/build"
	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/tarstream"
)

func Download(ctx context.Context, endpoint string, c *Cache, artifactID build.ID) error {
	if _, unlock, err := c.Get(artifactID); err == nil {
		unlock()
		return nil
	}

	dir, commit, abort, err := c.Create(artifactID)
	if err != nil {
		return err
	}

	u := strings.TrimRight(endpoint, "/") + "/artifact?id=" + artifactID.String()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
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
		return fmt.Errorf("artifact download failed: %s", resp.Status)
	}

	if err := tarstream.Receive(dir, resp.Body); err != nil {
		_ = abort()
		return err
	}

	return commit()
}
