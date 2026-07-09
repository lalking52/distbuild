//go:build !solution

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"gitlab.com/slon/shad-go/BHW-02-Distbuild/distbuild/pkg/build"
	"go.uber.org/zap"
)

type BuildClient struct {
	l   *zap.Logger
	end string
}

func NewBuildClient(l *zap.Logger, endpoint string) *BuildClient {
	return &BuildClient{l: l, end: strings.TrimRight(endpoint, "/")}
}

type statusReader struct {
	dec  *json.Decoder
	body io.Closer
}

func (r *statusReader) Next() (*StatusUpdate, error) {
	var u StatusUpdate
	if err := r.dec.Decode(&u); err != nil {
		if err == io.EOF {
			return nil, io.EOF
		}

		return nil, err
	}

	return &u, nil
}

func (r *statusReader) Close() error {
	return r.body.Close()
}

func (c *BuildClient) StartBuild(
	ctx context.Context,
	request *BuildRequest,
) (*BuildStarted, StatusReader, error) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(request); err != nil {
		return nil, nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.end+"/build", &buf)
	if err != nil {
		return nil, nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, nil, err
	}

	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()

		b, _ := io.ReadAll(resp.Body)

		return nil, nil, fmt.Errorf("build start failed: %s", strings.TrimSpace(string(b)))
	}

	dec := json.NewDecoder(resp.Body)

	var started BuildStarted
	if err := dec.Decode(&started); err != nil {
		_ = resp.Body.Close()
		return nil, nil, err
	}

	c.l.Debug("build started", zap.String("build_id", started.ID.String()))

	return &started, &statusReader{dec: dec, body: resp.Body}, nil
}

func (c *BuildClient) SignalBuild(
	ctx context.Context,
	buildID build.ID,
	signal *SignalRequest,
) (*SignalResponse, error) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(signal); err != nil {
		return nil, err
	}

	u := c.end + "/signal"
	q := url.Values{}
	q.Set("build_id", buildID.String())
	u += "?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, &buf)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("signal failed: %s", strings.TrimSpace(string(b)))
	}

	var r SignalResponse
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}

	return &r, nil
}
