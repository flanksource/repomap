package imageupdate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Pinned image labels", func() {
	It("requests the digest in preference to a mutable tag", func() {
		writeDockerConfig(map[string]any{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v2/" {
				http.Error(w, r.URL.Path, http.StatusNotFound)
			}
		}))
		defer server.Close()
		digest := "sha256:" + strings.Repeat("a", 64)
		for _, suffix := range []string{"@" + digest, ":edge@" + digest, ":edge"} {
			_, _, err := NewLabelResolver().Labels(context.Background(), server.Listener.Addr().String()+"/team/app"+suffix)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("/manifests/" + strings.TrimLeft(strings.TrimPrefix(suffix, ":edge@"), "@:")))
		}
	})
})
