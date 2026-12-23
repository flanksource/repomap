package uir

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/repomap/deps"
)

type client struct {
	in   io.WriteCloser
	out  *bufio.Scanner
	done chan error
}

func startServer(facts FactsFunc) *client {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &client{in: inW, out: bufio.NewScanner(outR), done: make(chan error, 1)}
	c.out.Buffer(make([]byte, 1<<20), 1<<26)
	go func() {
		err := (&Server{Facts: facts, Version: "v-test"}).Serve(context.Background(), inR, outW)
		_ = outW.Close()
		c.done <- err
	}()
	return c
}

// call sends one line and returns the single response line, decoded generically.
func (c *client) call(line string) map[string]any {
	_, err := io.WriteString(c.in, line+"\n")
	Expect(err).NotTo(HaveOccurred())
	Expect(c.out.Scan()).To(BeTrue(), "expected a response line")
	var decoded map[string]any
	Expect(json.Unmarshal(c.out.Bytes(), &decoded)).To(Succeed(), "stdout must carry only JSON: %q", c.out.Text())
	return decoded
}

func errorCode(resp map[string]any) float64 { return resp["error"].(map[string]any)["code"].(float64) }

var _ = Describe("Server", func() {
	var (
		repo  string
		calls []deps.FactsOptions
		facts FactsFunc
	)
	BeforeEach(func() {
		repo = GinkgoT().TempDir()
		calls = nil
		set := factSet()
		set.Root.Dir = repo
		for path, data := range sources() {
			Expect(os.MkdirAll(filepath.Join(repo, filepath.Dir(path)), 0o755)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(repo, path), data, 0o644)).To(Succeed())
		}
		facts = func(_ context.Context, path string, opts deps.FactsOptions) (*deps.FactSet, error) {
			calls = append(calls, opts)
			if path == "broken" {
				return nil, errors.New("GITHUB_TOKEN is required for --security")
			}
			return set, nil
		}
	})

	It("drives initialize, publication and shutdown", func() {
		c := startServer(facts)
		init := c.call(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
		Expect(init["result"]).To(Equal(map[string]any{
			"name": "repomap", "version": "v-test", "protocol": "uir-producer/1", "methods": []any{"initialize", "publication", "shutdown"},
		}))

		pub := c.call(`{"jsonrpc":"2.0","id":"p","method":"publication","params":{"path":".","security":true}}`)
		Expect(pub["id"]).To(Equal("p"))
		encoded, err := json.Marshal(pub["result"])
		Expect(err).NotTo(HaveOccurred())
		var payload PublicationPayload
		Expect(json.Unmarshal(encoded, &payload)).To(Succeed())
		expected, err := Publication(func() *deps.FactSet { f := factSet(); f.Root.Dir = repo; return f }(), sources())
		Expect(err).NotTo(HaveOccurred())
		Expect(project(payload)).To(Equal(project(expected)))
		Expect(calls).To(Equal([]deps.FactsOptions{{Security: true}}))

		down := c.call(`{"jsonrpc":"2.0","id":3,"method":"shutdown"}`)
		Expect(down).To(HaveKeyWithValue("result", BeNil()))
		Expect(down).To(HaveKey("result"))
		Expect(<-c.done).To(Succeed())
	})

	DescribeTable("answers protocol faults with JSON-RPC errors and keeps serving",
		func(line string, code int) {
			c := startServer(facts)
			Expect(errorCode(c.call(line))).To(Equal(float64(code)))
			Expect(c.call(`{"jsonrpc":"2.0","id":2,"method":"initialize"}`)).To(HaveKey("result"))
			Expect(c.in.Close()).To(Succeed())
			Expect(<-c.done).To(Succeed())
		},
		Entry("parse error", `{not json`, -32700),
		Entry("unknown method", `{"jsonrpc":"2.0","id":1,"method":"nope"}`, -32601),
		Entry("missing params", `{"jsonrpc":"2.0","id":1,"method":"publication"}`, -32602),
		Entry("unknown param", `{"jsonrpc":"2.0","id":1,"method":"publication","params":{"path":".","extra":1}}`, -32602),
		Entry("wrong jsonrpc version", `{"jsonrpc":"1.0","id":1,"method":"initialize"}`, -32600),
	)

	It("returns the producer error as an error object with its text in data, never a partial result", func() {
		c := startServer(facts)
		resp := c.call(`{"jsonrpc":"2.0","id":1,"method":"publication","params":{"path":"broken","security":true}}`)
		Expect(resp).NotTo(HaveKey("result"))
		Expect(errorCode(resp)).To(Equal(float64(-32000)))
		data := resp["error"].(map[string]any)["data"].(map[string]any)
		Expect(data["error"]).To(Equal("GITHUB_TOKEN is required for --security"))
		Expect(c.in.Close()).To(Succeed())
		Expect(<-c.done).To(Succeed())
	})

	It("fails publication when a manifest changed on disk since the facts were collected", func() {
		Expect(os.WriteFile(filepath.Join(repo, goModPath), []byte("changed\n"), 0o644)).To(Succeed())
		c := startServer(facts)
		resp := c.call(`{"jsonrpc":"2.0","id":1,"method":"publication","params":{"path":"."}}`)
		Expect(resp["error"].(map[string]any)["message"]).To(ContainSubstring("changed since the facts were collected"))
		Expect(c.in.Close()).To(Succeed())
		Expect(<-c.done).To(Succeed())
	})
})
