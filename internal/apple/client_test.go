package apple

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

// gridPage serves the real fixture as an Apple list page would.
func gridPage(t *testing.T) http.HandlerFunc {
	t.Helper()
	body, err := os.ReadFile("../../testdata/refurb_grid.html")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(body)
	}
}

func TestNewClient(t *testing.T) {
	t.Run("a timeout is always set even when none is requested", func(t *testing.T) {
		// Given a caller that passes no timeout
		c := NewClient(0, "")
		// When the client is built / Then it still refuses to hang forever
		if c.HTTP.Timeout != DefaultTimeout {
			t.Errorf("got timeout %v, want %v", c.HTTP.Timeout, DefaultTimeout)
		}
	})
}

func TestFetch(t *testing.T) {
	t.Run("a healthy grid page yields the parsed products", func(t *testing.T) {
		// Given a server returning the real refurb grid
		srv := httptest.NewServer(gridPage(t))
		defer srv.Close()
		// When fetched
		got, err := NewClient(0, "").Fetch(context.Background(), srv.URL+"/tw/shop/refurbished/mac")
		// Then all tiles come back
		if err != nil {
			t.Fatalf("Fetch returned error: %v", err)
		}
		if len(got) != 10 {
			t.Fatalf("got %d products, want 10", len(got))
		}
	})

	t.Run("product URLs are absolute against the server that served them", func(t *testing.T) {
		// Given a server on an arbitrary host
		srv := httptest.NewServer(gridPage(t))
		defer srv.Close()
		// When fetched
		got, err := NewClient(0, "").Fetch(context.Background(), srv.URL+"/tw/shop/refurbished/mac")
		if err != nil {
			t.Fatalf("Fetch returned error: %v", err)
		}
		// Then the relative productDetailsUrl is rebased onto that host
		if !strings.HasPrefix(got[0].URL, srv.URL+"/tw/shop/product/") {
			t.Errorf("got URL %q, want prefix %q", got[0].URL, srv.URL+"/tw/shop/product/")
		}
	})

	t.Run("the browser-ish headers Apple expects are sent", func(t *testing.T) {
		// Given a server that records the request headers
		var gotHdr http.Header
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotHdr = r.Header.Clone()
			gridPage(t)(w, r)
		}))
		defer srv.Close()
		// When fetched with a cookie configured
		_, err := NewClient(0, "geo=TW; s_fid=abc").Fetch(context.Background(), srv.URL+"/x")
		if err != nil {
			t.Fatalf("Fetch returned error: %v", err)
		}
		// Then the request looks like Chrome on macOS, with the cookie attached
		for k, want := range map[string]string{
			"User-Agent":      "Mozilla/5.0 (Macintosh; Intel Mac OS X 11_2_1) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/89.0.4389.82 Safari/537.36",
			"Accept-Language": "en-US,en;q=0.9,zh-CN;q=0.8,zh;q=0.7,zh-TW;q=0.6",
			"Cookie":          "geo=TW; s_fid=abc",
			"Sec-Fetch-Mode":  "navigate",
		} {
			if got := gotHdr.Get(k); got != want {
				t.Errorf("header %s: got %q, want %q", k, got, want)
			}
		}
	})

	t.Run("an empty cookie field sends no Cookie header at all", func(t *testing.T) {
		// Given no cookie configured
		var gotHdr http.Header
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotHdr = r.Header.Clone()
			gridPage(t)(w, r)
		}))
		defer srv.Close()
		// When fetched
		if _, err := NewClient(0, "").Fetch(context.Background(), srv.URL+"/x"); err != nil {
			t.Fatalf("Fetch returned error: %v", err)
		}
		// Then no empty Cookie header is sent
		if _, ok := gotHdr["Cookie"]; ok {
			t.Errorf("got a Cookie header %q, want none", gotHdr.Get("Cookie"))
		}
	})

	t.Run("non-2xx status is an error rather than a silent empty result", func(t *testing.T) {
		// Given servers that reject the request
		for _, code := range []int{http.StatusForbidden, http.StatusInternalServerError, http.StatusFound} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
			}))
			// When fetched / Then the status surfaces as an error
			_, err := NewClient(0, "").Fetch(context.Background(), srv.URL)
			if err == nil {
				t.Errorf("status %d: got nil error, want an error", code)
			} else if !strings.Contains(err.Error(), http.StatusText(code)) && !strings.Contains(err.Error(), "status") {
				t.Errorf("status %d: error %q mentions neither the status nor its text", code, err)
			}
			srv.Close()
		}
	})

	t.Run("a page without a grid reports ErrNoGrid through Fetch", func(t *testing.T) {
		// Given a 200 page that is no longer the refurb grid
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(`<html><body><div role="main">moved</div></body></html>`))
		}))
		defer srv.Close()
		// When fetched / Then the sentinel survives the call
		_, err := NewClient(0, "").Fetch(context.Background(), srv.URL)
		if !errors.Is(err, ErrNoGrid) {
			t.Fatalf("got err %v, want ErrNoGrid", err)
		}
	})

	t.Run("a cancelled context aborts the fetch", func(t *testing.T) {
		// Given a context cancelled before the request is made
		srv := httptest.NewServer(gridPage(t))
		defer srv.Close()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		// When fetched / Then the cancellation surfaces
		_, err := NewClient(0, "").Fetch(ctx, srv.URL)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got err %v, want context.Canceled", err)
		}
	})
}

// detailPage renders a product detail page whose .para-list carries the given
// spec bullets, matching the structure of Apple's real detail pages.
func detailPage(bullets ...string) string {
	var b strings.Builder
	b.WriteString(`<html><body><div class="para-list">`)
	for _, s := range bullets {
		b.WriteString("<p>" + s + "</p>")
	}
	b.WriteString(`</div></body></html>`)
	return b.String()
}

func TestFetchMem(t *testing.T) {
	tests := []struct {
		name string
		html string
		want string
	}{
		{
			name: "RAM is read from a realistic spec bullet",
			html: detailPage("Apple M4 Pro 晶片", "48GB 統一記憶體", "1TB SSD 儲存裝置"),
			want: "48gb",
		},
		{
			name: "a two-digit size is normalised to lowercase",
			html: detailPage("24GB 統一記憶體"),
			want: "24gb",
		},
		{
			name: "surrounding whitespace in the bullet is tolerated",
			html: detailPage("\n\t  16GB 統一記憶體  \n"),
			want: "16gb",
		},
		{
			name: "a Display with no memory spec yields an empty string",
			html: detailPage("27 吋 5K 視網膜顯示器", "奈米紋理玻璃"),
			want: "",
		},
		{
			name: "a page with no para-list at all yields an empty string",
			html: `<html><body><p>48GB 統一記憶體</p></body></html>`,
			want: "",
		},
		{
			name: "footnote prose mentioning GB does not match",
			// The anchor is what stops this: the size must open the bullet.
			html: detailPage("測試時使用配備 48GB 統一記憶體的 MacBook Pro 系統，實際結果可能不同。"),
			want: "",
		},
		{
			name: "storage bullets are not mistaken for memory",
			html: detailPage("512GB SSD 儲存裝置"),
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a detail page with these spec bullets
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte(tt.html))
			}))
			defer srv.Close()
			// When the RAM is looked up
			got, err := NewClient(0, "").FetchMem(context.Background(), srv.URL)
			// Then a missing spec is not an error, only an empty result
			if err != nil {
				t.Fatalf("FetchMem returned error: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}

	t.Run("a non-2xx detail page is an error", func(t *testing.T) {
		// Given a detail page that 404s
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()
		// When the RAM is looked up / Then the failure is reported
		if _, err := NewClient(0, "").FetchMem(context.Background(), srv.URL); err == nil {
			t.Error("got nil error, want an error for 404")
		}
	})
}

func TestBackfill(t *testing.T) {
	t.Run("only products missing memory are looked up", func(t *testing.T) {
		// Given a detail server counting how often it is asked
		var hits int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&hits, 1)
			w.Write([]byte(detailPage("48GB 統一記憶體")))
		}))
		defer srv.Close()
		in := []Product{
			{PartNumber: "A", Mem: "16gb", URL: srv.URL},
			{PartNumber: "B", Mem: "", URL: srv.URL},
			{PartNumber: "C", Mem: "", URL: srv.URL},
		}
		// When backfilled
		got := NewClient(0, "").Backfill(context.Background(), in)
		// Then the already-known value is untouched and the gaps are filled
		if got[0].Mem != "16gb" {
			t.Errorf("A: got Mem %q, want 16gb untouched", got[0].Mem)
		}
		if got[1].Mem != "48gb" || got[2].Mem != "48gb" {
			t.Errorf("B/C: got Mem %q and %q, want 48gb", got[1].Mem, got[2].Mem)
		}
		if n := atomic.LoadInt32(&hits); n != 2 {
			t.Errorf("got %d detail requests, want 2", n)
		}
	})

	t.Run("one failing lookup does not fail the whole batch", func(t *testing.T) {
		// Given a server that 500s for one product but serves the other
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "broken") {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Write([]byte(detailPage("32GB 統一記憶體")))
		}))
		defer srv.Close()
		in := []Product{
			{PartNumber: "BROKEN", Mem: "", URL: srv.URL + "/broken"},
			{PartNumber: "OK", Mem: "", URL: srv.URL + "/fine"},
		}
		// When backfilled
		got := NewClient(0, "").Backfill(context.Background(), in)
		// Then the batch survives: the failure leaves Mem empty, the rest fills
		if len(got) != 2 {
			t.Fatalf("got %d products, want 2", len(got))
		}
		if got[0].Mem != "" {
			t.Errorf("BROKEN: got Mem %q, want empty after a failed lookup", got[0].Mem)
		}
		if got[1].Mem != "32gb" {
			t.Errorf("OK: got Mem %q, want 32gb", got[1].Mem)
		}
	})

	t.Run("a cancelled context stops further lookups", func(t *testing.T) {
		// Given a context already cancelled
		var hits int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&hits, 1)
			w.Write([]byte(detailPage("48GB 統一記憶體")))
		}))
		defer srv.Close()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		in := []Product{
			{PartNumber: "A", Mem: "", URL: srv.URL},
			{PartNumber: "B", Mem: "", URL: srv.URL},
		}
		// When backfilled / Then it returns the slice without doing the work
		got := NewClient(0, "").Backfill(ctx, in)
		if len(got) != 2 {
			t.Fatalf("got %d products, want 2", len(got))
		}
		for _, p := range got {
			if p.Mem != "" {
				t.Errorf("%s: got Mem %q, want empty under cancellation", p.PartNumber, p.Mem)
			}
		}
		if n := atomic.LoadInt32(&hits); n != 0 {
			t.Errorf("got %d detail requests, want 0 under cancellation", n)
		}
	})
}
