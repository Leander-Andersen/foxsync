package doctor

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tokenServer records every token the server is shown and lets a test break the answers.
func (r *rig) tokenServer(answer func(n int, w http.ResponseWriter) bool) *[]string {
	var shown []string
	r.intercept = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path != "/api/token" {
			return false
		}
		b, _ := io.ReadAll(q.Body)
		var in struct {
			RefreshToken string `json:"refresh_token"`
		}
		_ = json.Unmarshal(b, &in)
		shown = append(shown, in.RefreshToken)
		q.Body = io.NopCloser(strings.NewReader(string(b)))
		return answer(len(shown), w)
	}
	return &shown
}

func (r *rig) token() string {
	b, _ := os.ReadFile(filepath.Join(r.st.Env.DataDir, "refresh_token"))
	return strings.TrimSpace(string(b))
}

var oldToken = "fsr_" + strings.Repeat("0", 43)

func TestALostAnswerIsAskedForOnceMore(t *testing.T) {
	for name, raw := range map[string]string{"cut": "", "body cut": "HTTP/1.1 200 OK\r\ncontent-length: 300\r\n\r\n{\"acc"} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.healthy()
			r.rotate = true
			shown := r.tokenServer(func(n int, w http.ResponseWriter) bool {
				if n == 1 {
					cut(w, raw)
					return true
				}
				return false
			})
			rep := r.run()
			r.want(rep, "server.login", Pass)
			if len(*shown) != 2 || (*shown)[0] != oldToken || (*shown)[1] != oldToken {
				t.Fatalf("want the same token twice: %v", *shown)
			}
			if r.token() == oldToken {
				t.Fatal("the new token was not saved")
			}
		})
	}
}

func TestLostTwiceIsAFailureAndTheTokenIsNotSentAgain(t *testing.T) {
	r := newRig(t)
	r.healthy()
	shown := r.tokenServer(func(n int, w http.ResponseWriter) bool { cut(w, ""); return true })
	rep := r.run()
	x := r.want(rep, "server.login", Fail)
	if !strings.Contains(x.Message, "may be lost") || !strings.Contains(x.Fix, "enroll") {
		t.Fatalf("%+v", x)
	}
	if len(*shown) != 2 {
		t.Fatalf("exactly two sends: %v", *shown)
	}
}

// An attempt that took too long is not retried: the retry could arrive after the server's window.
func TestNoRetryOutsideTheWindow(t *testing.T) {
	if retryWithin+exchangeAttempt >= time.Minute || exchangeAttempt > retryWithin {
		t.Fatalf("a retry must reach the server inside its 60 s: %v + %v", retryWithin, exchangeAttempt)
	}
}

func TestDataFolderThatCannotBeWrittenKeepsTheToken(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	r := newRig(t)
	r.healthy()
	r.rotate = true
	shown := r.tokenServer(func(int, http.ResponseWriter) bool { return false })
	allow, err := denyWrite(r.st.Env.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer allow()
	rep := r.run()
	x := r.want(rep, "server.login", Fail)
	if !strings.Contains(x.Message, "cannot be written") || rep.ExitCode != 2 {
		t.Fatalf("%+v", x)
	}
	if len(*shown) != 0 {
		t.Fatalf("the token was spent: %v", *shown)
	}
}

func TestASaveThatFailsAfterTheExchange(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	for name, recovers := range map[string]bool{"for good": false, "for a moment": true} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.healthy()
			r.rotate = true
			r.env.SaveRetry = 2 * time.Second
			dir := r.st.Env.DataDir
			var allow func()
			defer func() {
				if allow != nil {
					allow()
				}
			}()
			shown := r.tokenServer(func(int, http.ResponseWriter) bool {
				a, err := denyWrite(dir) // the disk turns unwritable while the server rotates
				if err != nil {
					t.Error(err)
					return false
				}
				allow = a
				if recovers {
					time.AfterFunc(500*time.Millisecond, a)
				}
				return false
			})
			rep := r.run()
			if len(*shown) != 1 {
				t.Fatalf("one exchange: %v", *shown)
			}
			if recovers {
				r.want(rep, "server.login", Pass)
				if r.token() == oldToken {
					t.Fatal("the new token was not saved")
				}
				return
			}
			x := r.want(rep, "server.login", Fail)
			if !strings.Contains(x.Message, "could not be saved") || !strings.Contains(x.Fix, "enroll") {
				t.Fatalf("%+v", x)
			}
		})
	}
}
