package desktop

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// TestWorkbenchFixturePerformance exercises the real HTTP handler and view
// builder against a 200 sessions x 500 events summary fixture. The fixture
// deliberately keeps event count in the summary: the first screen must not
// materialise transcript bodies.
func TestWorkbenchFixturePerformance(t *testing.T) {
	src := &fakeSources{
		snapshot: testSnapshot(),
		agents: []AgentObservation{{
			Agent: "codex", NodeID: "node_1", Available: true, Status: "ok",
			Models: []string{"gpt-5"}, Capabilities: []string{"session.start", "session.send_prompt"},
		}},
	}
	for i := 0; i < 200; i++ {
		src.sessions = append(src.sessions, SessionObservation{
			SessionID: fmt.Sprintf("ses_%03d", i), NodeID: "node_1", Adapter: "codex",
			State: "running", EventCount: 500,
		})
	}
	clock := domain.NewFakeClock(time.UnixMilli(1700000000000))
	signer := testSigner(t, src)
	b := NewBuilder(Config{Clock: clock, Sources: src})
	cache := NewCache(t.TempDir() + "/view.json")
	svc := NewCommandService(clock, 5*time.Minute, signer, &fakeSink{})
	app := NewApp(b, svc, cache, "sp_test", signer, AssetHandler())
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	client := &http.Client{Timeout: 5 * time.Second}
	var bytes int
	for i := 0; i < 5; i++ {
		bytes = fetchWorkbench(t, client, srv.URL+"/api/workbench?limit=50")
	}
	durations := make([]time.Duration, 0, 20)
	for i := 0; i < 20; i++ {
		start := time.Now()
		bytes = fetchWorkbench(t, client, srv.URL+"/api/workbench?limit=50")
		durations = append(durations, time.Since(start))
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p50 := durations[len(durations)/2]
	p95 := durations[(len(durations)*95)/100]
	fmt.Printf("PERF p50_ms=%d p95_ms=%d bytes=%d sessions=200 events_per_session=500\n", p50.Milliseconds(), p95.Milliseconds(), bytes)
	if p95 > 500*time.Millisecond {
		t.Fatalf("p95=%s exceeds 500ms", p95)
	}
	if bytes > 512*1024 {
		t.Fatalf("response bytes=%d exceeds 512KiB", bytes)
	}
}

func fetchWorkbench(t *testing.T, client *http.Client, url string) int {
	t.Helper()
	res, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", res.StatusCode)
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return len(body)
}
