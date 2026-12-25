package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type options struct {
	addr        string
	requests    int
	concurrency int
	seed        int64
	users       int
	seedURLs    int
	useGzip     bool
}

type stats struct {
	ok      atomic.Int64
	failed  atomic.Int64
	status  sync.Map
	skipped atomic.Int64
}

func (s *stats) record(code int) {
	v, ok := s.status.Load(code)
	if !ok {
		v, _ = s.status.LoadOrStore(code, new(atomic.Int64))
	}
	v.(*atomic.Int64).Add(1)

	if code >= 200 && code < 400 {
		s.ok.Add(1)
	} else {
		s.failed.Add(1)
	}
}

type idPool struct {
	mu  sync.RWMutex
	ids []string
}

func (p *idPool) add(id string) {
	p.mu.Lock()
	p.ids = append(p.ids, id)
	p.mu.Unlock()
}

func (p *idPool) pick(rnd *rand.Rand) (string, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if len(p.ids) == 0 {
		return "", false
	}

	return p.ids[rnd.Intn(len(p.ids))], true
}

func main() {
	var opt options
	flag.StringVar(&opt.addr, "addr", "http://localhost:8080", "base address of the running shortener")
	flag.IntVar(&opt.requests, "requests", 20000, "total number of requests to send")
	flag.IntVar(&opt.concurrency, "concurrency", 50, "number of concurrent workers")
	flag.Int64Var(&opt.seed, "seed", 42, "random seed, keep identical between runs")
	flag.IntVar(&opt.users, "users", 8, "number of distinct authenticated identities")
	flag.IntVar(&opt.seedURLs, "seed-urls", 500, "number of URLs created in the seeding phase")
	flag.BoolVar(&opt.useGzip, "gzip", true, "exercise gzip request and response compression")
	flag.Parse()

	opt.addr = strings.TrimRight(opt.addr, "/")

	if err := run(opt); err != nil {
		fmt.Fprintln(os.Stderr, "loadgen:", err)
		os.Exit(1)
	}
}

func run(opt options) error {
	if opt.users < 1 {
		return fmt.Errorf("users must be positive, got %d", opt.users)
	}
	if opt.concurrency < 1 {
		return fmt.Errorf("concurrency must be positive, got %d", opt.concurrency)
	}

	clients, err := newClients(opt.users)
	if err != nil {
		return err
	}

	if err := warmup(opt, clients); err != nil {
		return err
	}

	pool := &idPool{}
	st := &stats{}

	// Only the two load phases are timed: the warm-up and the per-user checks
	// issue requests of their own, which st does not count.
	fmt.Printf("seeding %d urls...\n", opt.seedURLs)
	seedStart := time.Now()
	created := seed(opt, clients, pool, st)
	elapsed := time.Since(seedStart)

	if err := checkUserLinks(opt, clients, created); err != nil {
		return err
	}

	fmt.Printf("sending %d requests with %d workers...\n", opt.requests, opt.concurrency)
	mixedStart := time.Now()
	mixed(opt, clients, pool, st)
	elapsed += time.Since(mixedStart)

	if err := reportUserLinks(opt, clients, "after the mixed phase"); err != nil {
		return err
	}

	total := st.ok.Load() + st.failed.Load()

	fmt.Printf("\ndone in %s\n", elapsed.Round(time.Millisecond))
	fmt.Printf("requests: %d  ok: %d  failed: %d  skipped: %d\n",
		total, st.ok.Load(), st.failed.Load(), st.skipped.Load())
	if elapsed > 0 {
		fmt.Printf("throughput: %.0f req/s\n", float64(total)/elapsed.Seconds())
	}

	fmt.Println("status codes:")
	st.status.Range(func(k, v any) bool {
		fmt.Printf("  %d: %d\n", k.(int), v.(*atomic.Int64).Load())
		return true
	})

	if st.ok.Load() == 0 {
		return fmt.Errorf("no successful requests")
	}

	return nil
}

func newClients(n int) ([]*http.Client, error) {
	clients := make([]*http.Client, n)
	for i := range clients {
		jar, err := cookiejar.New(nil)
		if err != nil {
			return nil, fmt.Errorf("failed to create a cookie jar: %w", err)
		}

		clients[i] = &http.Client{
			Jar:     jar,
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        256,
				MaxIdleConnsPerHost: 256,
				DisableCompression:  true,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}

	return clients, nil
}

func warmup(opt options, clients []*http.Client) error {
	addr, err := url.Parse(opt.addr)
	if err != nil {
		return fmt.Errorf("failed to parse %q: %w", opt.addr, err)
	}

	for i, client := range clients {
		if _, code, ok := do(opt, client, http.MethodGet, opt.addr+"/api/user/urls", nil, ""); !ok {
			return fmt.Errorf("client %d: failed to obtain an auth cookie, status %d", i, code)
		}

		if !hasAuthCookie(client, addr) {
			return fmt.Errorf("client %d: the server issued no %q cookie", i, authCookieName)
		}
	}

	return nil
}

func hasAuthCookie(client *http.Client, addr *url.URL) bool {
	for _, cookie := range client.Jar.Cookies(addr) {
		if cookie.Name == authCookieName {
			return true
		}
	}

	return false
}

func countUserURLs(opt options, client *http.Client) (int, error) {
	body, code, ok := do(opt, client, http.MethodGet, opt.addr+"/api/user/urls", nil, "")
	if !ok {
		return 0, fmt.Errorf("the url list request failed with status %d", code)
	}

	switch code {
	case http.StatusNoContent:
		return 0, nil
	case http.StatusOK:
		var items []struct {
			ShortURL string `json:"short_url"`
		}
		if err := json.Unmarshal(body, &items); err != nil {
			return 0, fmt.Errorf("failed to decode the url list: %w", err)
		}

		return len(items), nil
	default:
		return 0, fmt.Errorf("the url list request answered with status %d", code)
	}
}

func userLinkCounts(opt options, clients []*http.Client) ([]int, error) {
	counts := make([]int, len(clients))
	for i, client := range clients {
		count, err := countUserURLs(opt, client)
		if err != nil {
			return nil, fmt.Errorf("client %d: %w", i, err)
		}

		counts[i] = count
	}

	return counts, nil
}

func printUserLinks(counts []int, when string) int {
	total := 0

	fmt.Printf("links per user %s:\n", when)
	for i, count := range counts {
		total += count
		fmt.Printf("  user %d: %d\n", i, count)
	}
	fmt.Printf("  total: %d\n", total)

	return total
}

func reportUserLinks(opt options, clients []*http.Client, when string) error {
	counts, err := userLinkCounts(opt, clients)
	if err != nil {
		return err
	}

	printUserLinks(counts, when)

	return nil
}

func checkUserLinks(opt options, clients []*http.Client, created int) error {
	counts, err := userLinkCounts(opt, clients)
	if err != nil {
		return err
	}

	if total := printUserLinks(counts, "after seeding"); total != created {
		return fmt.Errorf("links per user add up to %d, but seeding created %d: client identities are not stable",
			total, created)
	}

	return nil
}

func seed(opt options, clients []*http.Client, pool *idPool, st *stats) int {
	var wg sync.WaitGroup
	var created atomic.Int64

	perWorker := split(opt.seedURLs, opt.concurrency)
	for w, count := range perWorker {
		if count == 0 {
			continue
		}

		wg.Add(1)
		go func(worker, count int) {
			defer wg.Done()

			rnd := rand.New(rand.NewSource(opt.seed + int64(worker)*7919))
			client := clients[worker%len(clients)]

			for i := range count {
				target := fmt.Sprintf("https://example.com/seed/%d/%d/%s", worker, i, randomSlug(rnd))

				id, code := shortenPlain(opt, client, target)
				st.record(code)
				if code == http.StatusCreated {
					created.Add(1)
				}
				if id != "" {
					pool.add(id)
				}
			}
		}(w, count)
	}

	wg.Wait()

	return int(created.Load())
}

func mixed(opt options, clients []*http.Client, pool *idPool, st *stats) {
	var wg sync.WaitGroup

	perWorker := split(opt.requests, opt.concurrency)
	for w, count := range perWorker {
		if count == 0 {
			continue
		}

		wg.Add(1)
		go func(worker, count int) {
			defer wg.Done()

			rnd := rand.New(rand.NewSource(opt.seed + int64(worker)*104729))
			client := clients[worker%len(clients)]

			for i := range count {
				switch n := rnd.Intn(100); {
				case n < 40:
					id, ok := pool.pick(rnd)
					if !ok {
						st.skipped.Add(1)
						continue
					}
					st.record(redirect(opt, client, id))

				case n < 60:
					target := fmt.Sprintf("https://example.com/plain/%d/%d/%s", worker, i, randomSlug(rnd))
					id, code := shortenPlain(opt, client, target)
					st.record(code)
					if id != "" {
						pool.add(id)
					}

				case n < 80:
					target := fmt.Sprintf("https://example.com/json/%d/%d/%s", worker, i, randomSlug(rnd))
					id, code := shortenJSON(opt, client, target)
					st.record(code)
					if id != "" {
						pool.add(id)
					}

				case n < 90:
					st.record(shortenBatch(opt, client, worker, i, rnd, pool))

				case n < 98:
					st.record(userURLs(opt, client))

				default:
					st.record(deleteUserURLs(opt, client, rnd, pool))
				}
			}
		}(w, count)
	}

	wg.Wait()
}

func shortenPlain(opt options, client *http.Client, target string) (string, int) {
	body, code, ok := do(opt, client, http.MethodPost, opt.addr+"/", []byte(target), "text/plain")
	if !ok {
		return "", code
	}

	return extractID(string(body)), code
}

func shortenJSON(opt options, client *http.Client, target string) (string, int) {
	payload, err := json.Marshal(map[string]string{"url": target})
	if err != nil {
		return "", 0
	}

	body, code, ok := do(opt, client, http.MethodPost, opt.addr+"/api/shorten", payload, "application/json")
	if !ok {
		return "", code
	}

	var decoded struct {
		Result string `json:"result"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return "", code
	}

	return extractID(decoded.Result), code
}

func shortenBatch(opt options, client *http.Client, worker, iteration int, rnd *rand.Rand, pool *idPool) int {
	size := 10 + rnd.Intn(41)
	items := make([]map[string]string, 0, size)
	for i := range size {
		items = append(items, map[string]string{
			"correlation_id": fmt.Sprintf("%d-%d-%d", worker, iteration, i),
			"original_url":   fmt.Sprintf("https://example.com/batch/%d/%d/%d/%s", worker, iteration, i, randomSlug(rnd)),
		})
	}

	payload, err := json.Marshal(items)
	if err != nil {
		return 0
	}

	body, code, ok := do(opt, client, http.MethodPost, opt.addr+"/api/shorten/batch", payload, "application/json")
	if !ok {
		return code
	}

	var decoded []struct {
		ShortURL string `json:"short_url"`
	}
	if err := json.Unmarshal(body, &decoded); err == nil {
		for _, item := range decoded {
			if id := extractID(item.ShortURL); id != "" {
				pool.add(id)
			}
		}
	}

	return code
}

func redirect(opt options, client *http.Client, id string) int {
	_, code, _ := do(opt, client, http.MethodGet, opt.addr+"/"+id, nil, "")

	return code
}

func userURLs(opt options, client *http.Client) int {
	_, code, _ := do(opt, client, http.MethodGet, opt.addr+"/api/user/urls", nil, "")

	return code
}

func deleteUserURLs(opt options, client *http.Client, rnd *rand.Rand, pool *idPool) int {
	ids := make([]string, 0, 16)
	for range 16 {
		if id, ok := pool.pick(rnd); ok {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return 0
	}

	payload, err := json.Marshal(ids)
	if err != nil {
		return 0
	}

	_, code, _ := do(opt, client, http.MethodDelete, opt.addr+"/api/user/urls", payload, "application/json")

	return code
}

func do(opt options, client *http.Client, method, url string, body []byte, contentType string) ([]byte, int, bool) {
	var reader io.Reader
	compressed := false

	if len(body) > 0 {
		if opt.useGzip {
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			if _, err := gz.Write(body); err == nil && gz.Close() == nil {
				reader = &buf
				compressed = true
			}
		}
		if reader == nil {
			reader = bytes.NewReader(body)
		}
	}

	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		return nil, 0, false
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if compressed {
		req.Header.Set("Content-Encoding", "gzip")
	}
	if opt.useGzip {
		req.Header.Set("Accept-Encoding", "gzip")
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, false
	}
	defer resp.Body.Close()

	payload, err := readBody(resp)
	if err != nil {
		return nil, resp.StatusCode, false
	}

	return payload, resp.StatusCode, true
}

func readBody(resp *http.Response) ([]byte, error) {
	var reader io.Reader = resp.Body

	if resp.Header.Get("Content-Encoding") == "gzip" {
		gr, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		defer gr.Close()

		reader = gr
	}

	return io.ReadAll(reader)
}

func extractID(shortURL string) string {
	shortURL = strings.TrimSpace(shortURL)
	if shortURL == "" {
		return ""
	}

	idx := strings.LastIndex(shortURL, "/")
	if idx < 0 || idx == len(shortURL)-1 {
		return ""
	}

	return shortURL[idx+1:]
}

const authCookieName = "auth"

const slugAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

func randomSlug(rnd *rand.Rand) string {
	b := make([]byte, 12)
	for i := range b {
		b[i] = slugAlphabet[rnd.Intn(len(slugAlphabet))]
	}

	return string(b)
}

func split(total, n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = total / n
		if i < total%n {
			out[i]++
		}
	}

	return out
}
