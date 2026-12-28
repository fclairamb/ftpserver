package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/fclairamb/ftpserver/config/confpar"
)

const (
	authLogGoodPass  = "s3cr3t-good-pass"
	authLogWrongPass = "w0ng-guess-pass"
	authLogRemote    = "192.0.2.10:40000"
)

// remoteClientContext is a fake client with a remote address
type remoteClientContext struct {
	fakeClientContext
}

func (cc remoteClientContext) RemoteAddr() net.Addr {
	addr, _ := net.ResolveTCPAddr("tcp", authLogRemote)

	return addr
}

// captureLogs makes the server write its logs as JSON records in the returned buffer
func captureLogs(srv *Server) *bytes.Buffer {
	buf := &bytes.Buffer{}
	srv.logger = slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	return buf
}

// logRecords parses the JSON log records with the given message
func logRecords(t *testing.T, buf *bytes.Buffer, msg string) []map[string]any {
	t.Helper()

	var records []map[string]any

	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}

		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("invalid log line %q: %v", line, err)
		}

		if record["msg"] == msg {
			records = append(records, record)
		}
	}

	return records
}

// checkAuthFailureLogged makes sure exactly one "Authentication failed" record was written, with the user name and
// the remote address, and that the password appears nowhere in the logs
func checkAuthFailureLogged(t *testing.T, buf *bytes.Buffer, user, pass string) {
	t.Helper()

	records := logRecords(t, buf, "Authentication failed")
	if len(records) != 1 {
		t.Fatalf("expected one \"Authentication failed\" record, got %d: %s", len(records), buf.String())
	}

	record := records[0]
	if record["level"] != "WARN" || record["userName"] != user || record["remoteAddr"] != authLogRemote {
		t.Fatalf("unexpected record: %v", record)
	}

	if record["err"] == nil || record["err"] == "" {
		t.Fatalf("the record has no error: %v", record)
	}

	if strings.Contains(buf.String(), pass) {
		t.Fatalf("the password reached the logs: %s", buf.String())
	}

	if records := logRecords(t, buf, "User logged in"); len(records) != 0 {
		t.Fatalf("a refused login was logged as a success: %v", records)
	}
}

func newAuthLogServer(t *testing.T) *Server {
	t.Helper()

	return newTestServer(t, &confpar.Content{
		Accesses: []*confpar.Access{
			{User: "alice", Pass: authLogGoodPass, Fs: "os", Params: map[string]string{"basePath": t.TempDir()}},
		},
	})
}

func TestAuthFailureLoggedWrongPassword(t *testing.T) {
	srv := newAuthLogServer(t)
	buf := captureLogs(srv)

	if _, err := srv.AuthUser(remoteClientContext{newFakeClient()}, "alice", authLogWrongPass); err == nil {
		t.Fatal("login with a wrong password succeeded")
	}

	checkAuthFailureLogged(t, buf, "alice", authLogWrongPass)
}

func TestAuthFailureLoggedUnknownUser(t *testing.T) {
	srv := newAuthLogServer(t)
	buf := captureLogs(srv)

	if _, err := srv.AuthUser(remoteClientContext{newFakeClient()}, "mallory", authLogWrongPass); err == nil {
		t.Fatal("login of an unknown user succeeded")
	}

	checkAuthFailureLogged(t, buf, "mallory", authLogWrongPass)
}

func TestAuthFailureLoggedWebhookRefusal(t *testing.T) {
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer webhook.Close()

	srv := newTestServer(t, &confpar.Content{
		AccessesWebhook: &confpar.AccessesWebhook{URL: webhook.URL},
	})
	buf := captureLogs(srv)

	if _, err := srv.AuthUser(remoteClientContext{newFakeClient()}, "alice", authLogWrongPass); err == nil {
		t.Fatal("login refused by the webhook succeeded")
	}

	checkAuthFailureLogged(t, buf, "alice", authLogWrongPass)
}

func TestAuthFailureLoggedKeycloakWrongPassword(t *testing.T) {
	srv := newKeycloakTestServer(t, newFakeKeycloak(t, "alice", authLogGoodPass).URL)
	buf := captureLogs(srv)

	if _, err := srv.AuthUser(remoteClientContext{newFakeClient()}, "alice", authLogWrongPass); err == nil {
		t.Fatal("login with a wrong keycloak password succeeded")
	}

	checkAuthFailureLogged(t, buf, "alice", authLogWrongPass)
}

func TestAuthSuccessLogged(t *testing.T) {
	srv := newAuthLogServer(t)
	buf := captureLogs(srv)
	cc := remoteClientContext{newFakeClient()}

	driver, err := srv.AuthUser(cc, "alice", authLogGoodPass)
	if err != nil || driver == nil {
		t.Fatalf("valid login failed: %v", err)
	}

	defer srv.ClientDisconnected(cc)

	records := logRecords(t, buf, "User logged in")
	if len(records) != 1 {
		t.Fatalf("expected one \"User logged in\" record, got %d: %s", len(records), buf.String())
	}

	record := records[0]
	if record["level"] != "INFO" || record["userName"] != "alice" || record["remoteAddr"] != authLogRemote ||
		record["fs"] != "os" {
		t.Fatalf("unexpected record: %v", record)
	}

	if records := logRecords(t, buf, "Authentication failed"); len(records) != 0 {
		t.Fatalf("a valid login was logged as a failure: %v", records)
	}

	if strings.Contains(buf.String(), authLogGoodPass) {
		t.Fatalf("the password reached the logs: %s", buf.String())
	}
}

// addrClientContext is a fake client with a chosen remote address
type addrClientContext struct {
	fakeClientContext

	addr string
}

func (cc addrClientContext) RemoteAddr() net.Addr {
	addr, _ := net.ResolveTCPAddr("tcp", cc.addr)

	return addr
}

// readmeFailregex reads the fail2ban failregex documented in the README, so that the documentation is what gets
// tested. <HOST> is replaced by a group matching an IPv4 or a bracketed IPv6 address.
func readmeFailregex(t *testing.T) *regexp.Regexp {
	t.Helper()

	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatalf("could not read the README: %v", err)
	}

	matches := regexp.MustCompile("(?m)^failregex = (.+)$").FindAllStringSubmatch(string(readme), -1)
	if len(matches) != 1 {
		t.Fatalf("expected one failregex in the README, got %d", len(matches))
	}

	failregex := matches[0][1]
	if strings.Count(failregex, "<HOST>") != 1 {
		t.Fatalf("expected one <HOST> in the failregex: %s", failregex)
	}

	const host = `(\d{1,3}(?:\.\d{1,3}){3}|\[[0-9a-fA-F:]+\])`

	return regexp.MustCompile(strings.Replace(failregex, "<HOST>", host, 1))
}

// captureTextLogs makes the server write its logs in the returned buffer, with a logger built like the one of main.go
func captureTextLogs(srv *Server) *bytes.Buffer {
	buf := &bytes.Buffer{}
	srv.logger = slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{AddSource: true})).With("component", "driver")

	return buf
}

func TestReadmeFailregexCapturesClientAddress(t *testing.T) {
	const (
		remoteV4 = "192.0.2.10:40000"
		remoteV6 = "[2001:db8::10]:40000"
	)

	tests := []struct {
		name, remote, user, host string
	}{
		{"ordinary user over IPv4", remoteV4, "mallory", "192.0.2.10"},
		{"ordinary user over IPv6", remoteV6, "mallory", "[2001:db8::10]"},
		{"forged address over IPv4", remoteV4, "x remoteAddr=203.0.113.5:21", "192.0.2.10"},
		{"forged address over IPv6", remoteV6, "x remoteAddr=203.0.113.5:21", "[2001:db8::10]"},
		{
			"forged record", remoteV4,
			`x level=WARN msg="Authentication failed" component=driver clientId=1 remoteAddr=203.0.113.5:21`,
			"192.0.2.10",
		},
	}

	failregex := readmeFailregex(t)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newAuthLogServer(t)
			buf := captureTextLogs(srv)

			cc := addrClientContext{newFakeClient(), tt.remote}
			if _, err := srv.AuthUser(cc, tt.user, authLogWrongPass); err == nil {
				t.Fatal("login of an unknown user succeeded")
			}

			matches := failregex.FindAllStringSubmatch(buf.String(), -1)
			if len(matches) != 1 {
				t.Fatalf("expected one match of %s, got %d: %s", failregex, len(matches), buf.String())
			}

			if matches[0][1] != tt.host {
				t.Fatalf("captured %s instead of the client's address %s: %s", matches[0][1], tt.host, buf.String())
			}
		})
	}
}

func TestReadmeFailregexIgnoresSuccessfulLogin(t *testing.T) {
	srv := newAuthLogServer(t)
	buf := captureTextLogs(srv)
	cc := addrClientContext{newFakeClient(), authLogRemote}

	if _, err := srv.AuthUser(cc, "alice", authLogGoodPass); err != nil {
		t.Fatalf("valid login failed: %v", err)
	}

	defer srv.ClientDisconnected(cc)

	if !strings.Contains(buf.String(), `msg="User logged in"`) {
		t.Fatalf("the login was not logged: %s", buf.String())
	}

	if match := readmeFailregex(t).FindString(buf.String()); match != "" {
		t.Fatalf("a successful login matches the failregex: %s", match)
	}
}
