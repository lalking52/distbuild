//go:build !solution

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"go.uber.org/zap"
)

type HeartbeatClient struct {
	l   *zap.Logger
	end string
}

func NewHeartbeatClient(l *zap.Logger, endpoint string) *HeartbeatClient {
	return &HeartbeatClient{l: l, end: strings.TrimRight(endpoint, "/")}
}

func (c *HeartbeatClient) Heartbeat(
	ctx context.Context,
	req *HeartbeatRequest,
) (*HeartbeatResponse, error) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(req); err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.end+"/heartbeat", &buf)
	if err != nil {
		return nil, err
	}

	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("heartbeat failed: %s", strings.TrimSpace(string(b)))
	}

	var r HeartbeatResponse
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}

	c.l.Debug("heartbeat", zap.String("worker", req.WorkerID.String()))

	return &r, nil
}
