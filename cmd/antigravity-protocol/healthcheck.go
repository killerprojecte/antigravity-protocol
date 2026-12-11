package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/gateway"
)

// healthcheckCommand probes the running server without opening its account or
// response stores. In particular, the response database is already locked by
// the server, and an empty account store is a valid deployment state.
func healthcheckCommand(ctx context.Context, args []string, out, errOut io.Writer) error {
	f, common := newFlags("healthcheck", errOut)
	timeout := f.Duration("timeout", 3*time.Second, "probe timeout (greater than zero, at most 30s)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if err := noArgs(f); err != nil {
		return err
	}
	if *timeout <= 0 || *timeout > 30*time.Second {
		return errors.New("healthcheck timeout must be greater than zero and at most 30s")
	}
	c, err := common.load()
	if err != nil {
		return err
	}
	target, err := healthcheckURL(c.Listen)
	if err != nil {
		return err
	}
	// Only the listen address is needed. Do not validate account, proxy, API key,
	// or upstream settings, and never send this local probe through a proxy.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DisableKeepAlives = true
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   *timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("healthcheck request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck returned HTTP %d", response.StatusCode)
	}
	const maxBody = 4096
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
	if err != nil {
		return fmt.Errorf("read healthcheck response: %w", err)
	}
	if len(body) > maxBody {
		return errors.New("healthcheck response exceeds 4096 bytes")
	}
	var result struct {
		Status          string `json:"status"`
		ProtocolVersion string `json:"protocol_version"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return errors.New("healthcheck returned invalid JSON")
	}
	if result.Status != "ok" || result.ProtocolVersion != gateway.NativeVersion {
		return errors.New("healthcheck returned an unexpected status or protocol version")
	}
	_, err = fmt.Fprintln(out, "ok")
	return err
}

func healthcheckURL(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("healthcheck listen must be host:port: %w", err)
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return "", errors.New("healthcheck requires a fixed listen port between 1 and 65535")
	}
	if host == "" {
		host = "127.0.0.1"
	} else if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		if ip.To4() != nil {
			host = "127.0.0.1"
		} else {
			host = "::1"
		}
	}
	target := url.URL{Scheme: "http", Host: net.JoinHostPort(host, port), Path: "/healthz"}
	return target.String(), nil
}
