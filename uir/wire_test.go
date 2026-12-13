package uir

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestUIR(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "repomap uir producer")
}

var _ = Describe("identity encoding", func() {
	// Expected values were computed with github.com/flanksource/uir
	// indexer.Identity / uir.Identifier for the same inputs.
	It("matches uir's canonical key, symbol id and identity key", func() {
		identity := Identity{ModuleKey: "repomap:/repo", PackagePath: "svc", Kind: "dep.package", Name: "golang.org/x/net", Discriminator: "go|v0.30.0"}
		Expect(identity.CanonicalKey()).To(Equal("10:uir-symbol,1:2,13:repomap:/repo,3:svc,11:dep.package,0:,16:golang.org/x/net,1:0,1:0,10:go|v0.30.0,"))
		Expect(SymbolID(identity)).To(Equal("39677eacb2888cb1a3398470b33700f7109a1ed031ec695dc5cc2abbcb5b73c2"))
		identifier := Identifier{Module: "repomap:/repo", Package: "svc", Type: "dep.package", Method: "golang.org/x/net", Signature: "go|v0.30.0", NodeType: nodeTypeFunction}
		Expect(identifier.IdentityKey()).To(Equal(`v1:["function","repomap:/repo","svc","dep.package","golang.org/x/net","","go|v0.30.0"]`))
	})
})
