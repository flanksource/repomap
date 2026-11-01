package security

import (
	"context"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Dependabot retrieval", func() {
	It("uses GITHUB_TOKEN before GH_TOKEN and excludes closed alerts", func() {
		GinkgoT().Setenv("GITHUB_TOKEN", "example-primary")
		GinkgoT().Setenv("GH_TOKEN", "example-secondary")
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.Header.Get("Authorization")).To(Equal("Bearer example-primary"))
			_, err := w.Write([]byte(`[{"number":1,"state":"dismissed","dependency":{"package":{"name":"example-lib"},"manifest_path":"package-lock.json"}}]`))
			Expect(err).NotTo(HaveOccurred())
		}))
		DeferCleanup(server.Close)
		alerts, err := (Client{BaseURL: server.URL}).Alerts(context.Background(), "acme/app")
		Expect(err).NotTo(HaveOccurred())
		Expect(alerts).To(BeEmpty())
	})
	It("rejects a malformed response instead of treating it as an empty list", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, err := w.Write([]byte(`null`))
			Expect(err).NotTo(HaveOccurred())
		}))
		DeferCleanup(server.Close)
		_, err := (Client{BaseURL: server.URL, Token: "example-token"}).Alerts(context.Background(), "acme/app")
		Expect(err).To(HaveOccurred())
	})
	It("refuses pagination to a different API origin", func() {
		_, err := paginationURL(`<https://other.example/alerts?after=cursor>; rel="next"`, "https://api.github.com")
		Expect(err).To(HaveOccurred())
	})
	It("reads every cursor page and sends the configured token", func() {
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			Expect(r.Header.Get("Authorization")).To(Equal("Bearer example-token"))
			Expect(r.URL.Query().Get("state")).To(Equal("open"))
			if calls == 1 {
				w.Header().Set("Link", "<http://"+r.Host+r.URL.Path+"?state=open&after=cursor>; rel=\"next\"")
			}
			_, err := w.Write([]byte(`[]`))
			Expect(err).NotTo(HaveOccurred())
		}))
		DeferCleanup(server.Close)
		_, err := (Client{BaseURL: server.URL, Token: "example-token"}).Alerts(context.Background(), "acme/app")
		Expect(err).NotTo(HaveOccurred())
		Expect(calls).To(Equal(2))
	})
	It("fails on denied access instead of returning no vulnerabilities", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
		DeferCleanup(server.Close)
		_, err := (Client{BaseURL: server.URL, Token: "example-token"}).Alerts(context.Background(), "acme/app")
		Expect(err).To(MatchError(ContainSubstring("403")))
	})
})
