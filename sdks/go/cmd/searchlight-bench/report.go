package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"
)

type report struct {
	SchemaVersion   int     `json:"schema_version"`
	WorkloadVersion int     `json:"workload_version"`
	Scenario        string  `json:"scenario"`
	Documents       int     `json:"documents"`
	Samples         int     `json:"samples"`
	Projection      bool    `json:"projection"`
	CorpusSHA       string  `json:"corpus_sha256"`
	ResultsSHA      string  `json:"results_sha256"`
	RPCs            int     `json:"rpcs"`
	Errors          int     `json:"errors"`
	Error           string  `json:"error,omitempty"`
	Stages          []stage `json:"stages"`
}

type stage struct {
	Name       string  `json:"name"`
	Workers    int     `json:"workers"`
	Operations int     `json:"operations"`
	RPCs       int     `json:"rpcs"`
	Errors     int     `json:"errors"`
	RPCErrors  int     `json:"rpc_errors"`
	FirstError string  `json:"first_error,omitempty"`
	Elapsed    float64 `json:"elapsed_ms"`
	Pacing     float64 `json:"pacing_ms"`
	Ops        float64 `json:"ops_per_second"`
	WallOps    float64 `json:"wall_ops_per_second"`
	P50        float64 `json:"p50_ms"`
	P95        float64 `json:"p95_ms"`
	P99        float64 `json:"p99_ms"`
	Documents  int     `json:"documents,omitempty"`
	Docs       float64 `json:"documents_per_second,omitempty"`
	Hits       int     `json:"hits,omitempty"`
	Judged     int     `json:"judged_queries,omitempty"`
	NDCG       float64 `json:"mean_ndcg_at_10,omitempty"`
	Precision  float64 `json:"precision_at_10,omitempty"`
	SHA        string  `json:"sha256"`
}

type sample struct {
	rpcs, docs, hits int
	rpcErrors        int
	rpcErr, err      error
	duration         time.Duration
	ndcg             float64
	judged           bool
	sum              string
}

func digest(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Stream the compact JSON array to avoid buffering a second copy of
// multi-KiB manuals. This has the same digest as digest(docs).
func corpusDigest(docs []article) string {
	h := sha256.New()
	h.Write([]byte("["))
	for i, a := range docs {
		if i != 0 {
			h.Write([]byte(","))
		}
		data, err := json.Marshal(a)
		if err != nil {
			panic(err)
		}
		h.Write(data)
	}
	h.Write([]byte("]"))
	return hex.EncodeToString(h.Sum(nil))
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func summarize(name string, workers int, samples []sample, elapsed, paced time.Duration) stage {
	s := stage{Name: name, Workers: workers, Operations: len(samples), Elapsed: ms(elapsed), Pacing: ms(paced)}
	times := make([]time.Duration, len(samples))
	sums := make([]string, len(samples))
	for i, x := range samples {
		times[i] = x.duration
		sums[i] = x.sum
		s.RPCs += x.rpcs
		s.RPCErrors += x.rpcErrors
		if x.rpcErr != nil {
			s.RPCErrors++
			x.err = x.rpcErr
		}
		if x.err != nil {
			s.Errors++
			if s.FirstError == "" {
				s.FirstError = fmt.Sprintf("sample %d: %v", i+1, x.err)
			}
			continue
		}
		s.Documents += x.docs
		s.Hits += x.hits
		if x.judged {
			s.Judged++
			s.NDCG += x.ndcg
			s.Precision += float64(min(x.hits, pageSize))
		}
	}
	if s.Judged > 0 {
		s.NDCG /= float64(s.Judged)
		// Successful queries contain only relevant hits. Missing ranks
		// still contribute zero to P@10, e.g. 0.1 for one unique match.
		s.Precision /= float64(pageSize * s.Judged)
	}
	s.SHA = digest(sums)
	slices.Sort(times)
	at := func(p int) float64 { return ms(times[(len(times)*p-1)/100]) }
	s.P50, s.P95, s.P99 = at(50), at(95), at(99)
	s.Ops = float64(s.Operations-s.Errors) / (elapsed - paced).Seconds()
	s.WallOps = float64(s.Operations-s.Errors) / elapsed.Seconds()
	s.Docs = float64(s.Documents) / (elapsed - paced).Seconds()
	return s
}

// Workers own disjoint slots. Hash in request order, never completion order.
// A bounded write burst leaves time for the asynchronous merge worker. Include
// all pauses in wall throughput and all attempted RPCs in latency and counts.
func (r *report) measure(name string, n, workers, burst int, run func(int) sample) bool {
	if workers != 1 && burst > 0 {
		panic("only serial writes can be paced")
	}
	samples := make([]sample, n)
	var paced time.Duration
	var wg sync.WaitGroup
	start := time.Now()
	for worker := range workers {
		wg.Go(func() {
			for i := worker; i < n; i += workers {
				samples[i] = run(i)
				if burst > 0 && ((i+1)%burst == 0 || i == n-1) {
					wait := time.Now()
					time.Sleep(1250 * time.Millisecond)
					paced += time.Since(wait)
				}
			}
		})
	}
	wg.Wait()
	return r.record(summarize(name, workers, samples, time.Since(start), paced))
}

func (r *report) record(s stage) bool {
	r.Stages = append(r.Stages, s)
	r.RPCs += s.RPCs
	r.Errors += s.Errors
	r.ResultsSHA = digest([]string{r.ResultsSHA, s.Name, s.SHA})
	return s.Errors == 0
}
