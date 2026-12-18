package images

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
)

func TestDriverRanges(t *testing.T) {
	for _, kind := range []string{"wrong-source", "wrong-range", "short", "tamper"} {
		c := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != NetKVMSource || r.Header.Get("Range") != "bytes=40425472-40427069" {
				t.Fatal("range")
			}
			status, size, offset := 206, 1598, 40425472
			switch kind {
			case "wrong-source":
				status = 200
			case "wrong-range":
				offset++
			case "short":
				size--
			}
			h := http.Header{}
			h.Set("Content-Range", fmt.Sprintf("bytes %d-40427069/877373440", offset))
			return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(bytes.NewReader(make([]byte, size)))}, nil
		})}
		if _, e := driverDisc(context.Background(), c); e == nil {
			t.Fatal("accepted invalid", kind)
		}
	}
}
func TestOfficialDriver(t *testing.T) {
	if os.Getenv("MEADOWVM_NETKVM_CHECK") != "1" {
		t.Skip("explicit network test")
	}
	b, err := DriverDisc(context.Background())
	if err != nil || len(b) != 581632 {
		t.Fatal(len(b), err)
	}
	t.Log("Verified driver image", len(b), NetKVMHash)
}
