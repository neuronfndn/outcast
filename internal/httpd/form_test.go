package httpd

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReadForm(t *testing.T) {
	defer func(d time.Duration) { formIO = d }(formIO)
	formIO = 200 * time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := &reqCtx{w: w, r: r}
		if err := readForm(c); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		// A merge may take longer than a form.
		select {
		case <-r.Context().Done():
			http.Error(w, "canceled", http.StatusInternalServerError)
		case <-time.After(2 * formIO):
			io.WriteString(w, "name is "+r.PostFormValue("name"))
		}
	}))
	defer srv.Close()
	send := func(size int, body string) string {
		t.Helper()
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: x\r\nConnection: close\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: %d\r\n\r\n%s", size, body)
		b, err := io.ReadAll(conn)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := send(8, "name=amy"); !strings.Contains(got, "name is amy") {
		t.Errorf("a normal form: %s", got)
	}
	if got := send(100, "name=amy"); !strings.Contains(got, " 422 ") || !strings.Contains(got, "did not arrive") {
		t.Errorf("a slow form: %s", got)
	}
	if got := send(maxForm+1, strings.Repeat("x", maxForm+1)); !strings.Contains(got, "too much text") {
		t.Errorf("a large form: %s", got)
	}
}
