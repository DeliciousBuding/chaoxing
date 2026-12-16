package upstream

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestSignRouteTransportRewritesAndFallsBack(t *testing.T) {
	for _, tc := range []struct {
		name         string
		routedStatus int
		routedErr    bool
		wantCalls    int
		wantStatus   int
		wantHosts    []string
		wantHostHdrs []string
		wantFinalErr bool
	}{
		{
			name: "routed success", routedStatus: 200, wantCalls: 1, wantStatus: 200,
			wantHosts: []string{signRouteHost}, wantHostHdrs: []string{signOriginHost},
		},
		{
			name: "404 falls back to origin", routedStatus: 404, wantCalls: 2, wantStatus: 200,
			wantHosts: []string{signRouteHost, signOriginHost}, wantHostHdrs: []string{signOriginHost, signOriginHost},
		},
		{
			name: "transport error falls back to origin", routedErr: true, wantCalls: 2, wantStatus: 200,
			wantHosts: []string{signRouteHost, signOriginHost}, wantHostHdrs: []string{signOriginHost, signOriginHost},
		},
		{
			name: "403 does not fall back", routedStatus: 403, wantCalls: 1, wantStatus: 403,
			wantHosts: []string{signRouteHost}, wantHostHdrs: []string{signOriginHost},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hosts, hostHeaders, bodies, paths, queries []string
			base := roundtrip(func(r *http.Request) (*http.Response, error) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				hosts = append(hosts, r.URL.Hostname())
				hostHeaders = append(hostHeaders, r.Host)
				bodies = append(bodies, string(body))
				paths = append(paths, r.URL.Path)
				queries = append(queries, r.URL.RawQuery)
				if r.URL.Hostname() == signRouteHost {
					if tc.routedErr {
						return nil, errors.New("synthetic connection failure")
					}
					if tc.routedStatus != 0 && tc.routedStatus != http.StatusOK {
						resp := response(r, "status")
						resp.StatusCode = tc.routedStatus
						return resp, nil
					}
				}
				return response(r, "ok"), nil
			})
			req, err := http.NewRequest(http.MethodPost,
				"https://mobilelearn.chaoxing.com/pptSign/stuSignajax?ignored=1",
				strings.NewReader("activeId=1&validate="))
			if err != nil {
				t.Fatal(err)
			}
			resp, err := (signRouteTransport{base: base}).RoundTrip(req)
			if (err != nil) != tc.wantFinalErr {
				t.Fatalf("err=%v", err)
			}
			if resp == nil || resp.StatusCode != tc.wantStatus {
				t.Fatalf("resp=%+v", resp)
			}
			if resp.Request != req {
				t.Fatal("response Request was not restored to the canonical request")
			}
			if len(hosts) != tc.wantCalls {
				t.Fatalf("calls=%d want %d", len(hosts), tc.wantCalls)
			}
			for i := range hosts {
				if hosts[i] != tc.wantHosts[i] || hostHeaders[i] != tc.wantHostHdrs[i] {
					t.Fatalf("call %d host=%q header=%q", i, hosts[i], hostHeaders[i])
				}
				if bodies[i] != "activeId=1&validate=" || paths[i] != "/pptSign/stuSignajax" || queries[i] != "ignored=1" {
					t.Fatalf("call %d mutated request body=%q path=%q query=%q", i, bodies[i], paths[i], queries[i])
				}
			}
		})
	}
}

func TestSignRouteTransportLeavesOtherHostsUntouched(t *testing.T) {
	calls := 0
	base := roundtrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Hostname() != "mooc1.chaoxing.com" || r.Host != "mooc1.chaoxing.com" {
			t.Fatalf("unrelated host rewritten: host=%q Host=%q", r.URL.Hostname(), r.Host)
		}
		return response(r, "ok"), nil
	})
	req, err := http.NewRequest(http.MethodGet, "https://mooc1.chaoxing.com/api", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (signRouteTransport{base: base}).RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
}

func TestNewAppliesSignRouteTransport(t *testing.T) {
	dir := t.TempDir()
	calls := 0
	c, err := New(Config{
		CredentialsPath: filepath.Join(dir, "credentials"), KeyPath: filepath.Join(dir, "key"),
		SessionPath: filepath.Join(dir, "session"), DeviceStatePath: filepath.Join(dir, "device-state.json"),
		Transport: roundtrip(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Hostname() != signRouteHost || r.Host != signOriginHost {
				t.Fatalf("transport saw host=%q Host=%q", r.URL.Hostname(), r.Host)
			}
			if r.URL.Path != "/v2/apis/active/getPPTActiveInfo" || r.URL.RawQuery != "activeId=9001" {
				t.Fatalf("path/query changed: %s?%s", r.URL.Path, r.URL.RawQuery)
			}
			if r.Header.Get("User-Agent") == "" {
				t.Fatal("missing user agent")
			}
			return response(r, `{"result":1,"data":{}}`), nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.get(context.Background(), "https://mobilelearn.chaoxing.com/v2/apis/active/getPPTActiveInfo?activeId=9001"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
}
