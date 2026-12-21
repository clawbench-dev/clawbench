package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"time"
)

var httpClient = &http.Client{Timeout: 20 * time.Second}

type netDialer = net.Dialer

func newJSONRequest(ctx context.Context, method, url string, body []byte) (*http.Request, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}
