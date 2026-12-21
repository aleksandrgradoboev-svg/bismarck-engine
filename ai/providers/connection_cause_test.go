package providers

import (
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
)

// pi "surfaces the reason from a real openai SDK connection failure"
// (error-body.test.ts, upstream 4c992154): a port that was listening and is
// closed refuses the dial, and the SDK's "Connection error." keeps the reason.
func TestSDKFetchErrorKeepsTheConnectionReason(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()

	_, sendErr := http.Post("http://"+addr+"/v1/chat/completions", "application/json", strings.NewReader("{}"))
	if sendErr == nil {
		t.Fatal("the closed port accepted the request")
	}
	got := sdkFetchError(&fetchRejection{err: sendErr}).Error()
	if want := "Connection error.: dial tcp " + addr + ": connect"; !strings.HasPrefix(got, want) {
		t.Fatalf("sdkFetchError = %q, want the prefix %q", got, want)
	}
	if got := openaiFetchError(&fetchRejection{err: sendErr}).Error(); !strings.HasPrefix(got, "Connection error.: dial tcp "+addr) {
		t.Fatalf("openaiFetchError = %q, want the reason too", got)
	}
}

func TestWithCauseDetail(t *testing.T) {
	// A custom client's error is its own: pi's deepest cause, as it is.
	custom := &fetchRejection{err: errors.New("other side closed"), custom: true}
	if got := sdkFetchError(custom).Error(); got != "Connection error.: other side closed" {
		t.Errorf("custom client: %q", got)
	}
	// pi "leaves errors without a cause unchanged": an empty reason adds nothing.
	if got := sdkFetchError(&fetchRejection{err: errors.New("  ")}).Error(); got != "Connection error." {
		t.Errorf("empty reason: %q", got)
	}
	// A reason the message already holds is not repeated.
	if got := withCauseDetail(errors.New("Connection error."), &fetchRejection{err: errors.New("error.")}).Error(); got != "Connection error." {
		t.Errorf("held reason: %q", got)
	}
	// The SDKs' timeout error has no cause and stays as it is.
	timeout := &fetchRejection{err: errors.New("operation timed out"), custom: true}
	if got := sdkFetchError(timeout); got != errAPIConnectionTimeout {
		t.Errorf("timeout: %v", got)
	}
}
