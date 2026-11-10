package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Client is the helper side of the channel.
type Client struct {
	base string
	hc   *http.Client
}

// NewClient returns a client for the service listening on addr (host:port).
func NewClient(addr string) *Client {
	return &Client{
		base: "http://" + addr,
		hc: &http.Client{Transport: &http.Transport{
			Proxy:                 nil, // never through the filtering proxy
			MaxIdleConns:          2,
			IdleConnTimeout:       30 * time.Second,
			ResponseHeaderTimeout: pollWait + 10*time.Second,
		}},
	}
}

func (c *Client) post(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("service answered %s", resp.Status)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(out)
}

// Report sends the status and returns what the service wants.
func (c *Client) Report(ctx context.Context, r Report) (ReportReply, error) {
	var rep ReportReply
	err := c.post(ctx, PathReport, r, &rep)
	return rep, err
}

// Poll waits for the next command. It returns nil when nothing arrived in time.
func (c *Client) Poll(ctx context.Context, user, instance string) (*Command, error) {
	q := url.Values{"user": {user}, "instance": {instance}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+PathPoll+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNoContent:
		return nil, nil
	case http.StatusOK:
		var cmd Command
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&cmd); err != nil {
			return nil, err
		}
		return &cmd, nil
	default:
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("service answered %s", resp.Status)
	}
}

// SendResult answers a command.
func (c *Client) SendResult(ctx context.Context, r Result) error {
	return c.post(ctx, PathResult, r, nil)
}
