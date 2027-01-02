package api_test

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/api"
)

// startShortTimeoutAPI serves with read and write timeouts far shorter than the
// streams in these tests stay open.
func startShortTimeoutAPI(t *testing.T) (string, string, string) {
	t.Helper()
	f, srv, token := startAPI(t, "timeouts.db")
	loaded := post(t, token, srv.URL+"/api/domains/load", map[string]any{"path": writeDomain(t)})
	domainID := loaded["domain"].(map[string]any)["id"].(string)
	admitted := post(t, token, srv.URL+"/api/cases", map[string]any{"domain_id": domainID, "item_id": "slow", "auto_advance": false})
	short := httptest.NewUnstartedServer(nil)
	short.Config = api.New(f, nil).HTTPServer("")
	short.Config.WriteTimeout, short.Config.ReadTimeout = 300*time.Millisecond, 300*time.Millisecond
	short.Start()
	t.Cleanup(short.Close)
	return short.URL, token, admitted["id"].(string)
}

func TestLiveStreamsOutliveTheWriteTimeout(t *testing.T) {
	url, token, caseID := startShortTimeoutAPI(t)
	for name, path := range map[string]string{
		"board":  "/api/cases/" + caseID + "/board/stream",
		"stream": "/api/v1/streams/cases/" + caseID + "?offset=-1&live=sse",
	} {
		t.Run(name, func(t *testing.T) {
			resp := streamReq(t, token, http.MethodGet, url+path, nil, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status %d", resp.StatusCode)
			}
			lines := make(chan string, 100)
			go func() {
				defer close(lines)
				scanner := bufio.NewScanner(resp.Body)
				for scanner.Scan() {
					lines <- scanner.Text()
				}
			}()
			time.Sleep(700 * time.Millisecond)
			if name == "board" {
				post(t, token, url+"/api/cases/"+caseID+"/board", map[string]any{"kind": "steer", "body": "late news"})
			} else {
				sent := streamReq(t, token, http.MethodPost, url+"/api/v1/streams/cases/"+caseID, []byte(`{"body":"late news"}`), map[string]string{"Content-Type": "application/json"})
				_ = sent.Body.Close()
			}
			wait := time.After(5 * time.Second)
			for {
				select {
				case line, open := <-lines:
					if !open {
						t.Fatal("the server cut the live stream off")
					}
					if strings.Contains(line, "late news") {
						return
					}
				case <-wait:
					t.Fatal("the late message never arrived")
				}
			}
		})
	}
}

func TestOtherRoutesKeepTheWriteTimeout(t *testing.T) {
	url, token, caseID := startShortTimeoutAPI(t)
	stream := url + "/api/v1/streams/cases/" + caseID
	go func() {
		time.Sleep(700 * time.Millisecond)
		req, _ := http.NewRequest(http.MethodPost, stream, strings.NewReader(`{"body":"late"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	req, _ := http.NewRequest(http.MethodGet, stream+"?offset=now&live=long-poll", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		if strings.Contains(err.Error(), "Client.Timeout") {
			t.Fatalf("the request ran into the client's limit instead: %v", err)
		}
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err == nil {
		t.Fatalf("an ordinary request outlived the write timeout: %d %s", resp.StatusCode, body)
	}
}
