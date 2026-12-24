package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/shiv3/gocpp/cp"
)

// TestServeBootPolicyKnownFromRegistry runs serve with the real hosted
// registry: a charge point is Pending until it is registered, Accepted after,
// and Pending again once the registration is deleted.
func TestServeBootPolicyKnownFromRegistry(t *testing.T) {
	authFile := filepath.Join(t.TempDir(), "auth.txt")
	if err := os.WriteFile(authFile, []byte("REG1:static\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := csmsCommand("serve", "--ocpp-addr", "127.0.0.1:0", "--control-addr", "127.0.0.1:0", "--announce",
		"--drain-timeout", "1s", "--hosted", "--hosted-mode", "private", "--basic-auth-file", authFile,
		"--controller-boot-policy", "--controller-known-from-registry")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := &lockedBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		_ = cmd.Wait()
	})
	first := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		if sc.Scan() {
			first <- sc.Text()
		}
		close(first)
		_, _ = io.Copy(io.Discard, stdout)
	}()
	var m []string
	select {
	case l := <-first:
		if m = sentinelRE.FindStringSubmatch(l); m == nil {
			t.Fatalf("first line %q is not the ports sentinel; stderr:\n%s", l, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("no ports sentinel; stderr:\n%s", stderr.String())
	}
	control := "http://127.0.0.1:" + m[2]
	do := func(method, path, body string) string {
		t.Helper()
		req, _ := http.NewRequest(method, control+path, strings.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			t.Fatalf("%s %s = %d %s", method, path, resp.StatusCode, out)
		}
		return string(out)
	}
	boot := func(password string) string {
		t.Helper()
		c := cp.NewClient("REG1", fmt.Sprintf("ws://127.0.0.1:%s/ocpp/REG1", m[1]), cp.WithSubProtocols("ocpp1.6"), cp.WithBasicAuth("REG1", password))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := c.Connect(ctx); err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		out, err := cp.CallRaw(ctx, c, "BootNotification", []byte(`{"chargePointVendor":"Acme","chargePointModel":"W1"}`))
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	// Unregistered, but listed in --basic-auth-file: connects, boots Pending.
	if got := boot("static"); !strings.Contains(got, `"Pending"`) {
		t.Errorf("unregistered boot = %s", got)
	}
	var reg struct {
		Result struct {
			Password string `json:"password"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(do(http.MethodPost, "/registrations", `{"cpId":"REG1","displayName":"one"}`)), &reg); err != nil || reg.Result.Password == "" {
		t.Fatalf("registration answer: %v", err)
	}
	if got := boot(reg.Result.Password); !strings.Contains(got, `"Accepted"`) {
		t.Errorf("registered boot = %s", got)
	}
	do(http.MethodDelete, "/registrations/REG1", "")
	if got := boot("static"); !strings.Contains(got, `"Pending"`) {
		t.Errorf("deleted boot = %s", got)
	}
}

func TestServeKnownFromRegistryNeedsHosted(t *testing.T) {
	cmd := csmsCommand("serve", "--ocpp-addr", "127.0.0.1:0", "--control-addr", "127.0.0.1:0",
		"--controller-boot-policy", "--controller-known-from-registry")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(stderr.String(), "--hosted") {
		t.Fatalf("err %v, stderr %s", err, stderr.String())
	}
}
