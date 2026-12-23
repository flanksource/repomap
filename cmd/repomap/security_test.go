package main

import (
	"context"

	"github.com/flanksource/clicky"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
)

var _ = Describe("security update CLI", func() {
	It("binds security and repository flags alongside preview flags", func() {
		var got DepsUpdateOptions
		root := &cobra.Command{Use: "example"}
		clicky.AddNamedCommandWithContext("update", root, DepsUpdateOptions{}, func(_ context.Context, options DepsUpdateOptions) (any, error) { got = options; return nil, nil })
		root.SetArgs([]string{"update", "--security", "--repo", "acme/app", "--check", "--recursive", "--update"})
		Expect(root.Execute()).To(Succeed())
		Expect(got.Security).To(BeTrue())
		Expect(got.Repository).To(Equal("acme/app"))
		Expect(got.Check).To(BeTrue())
		Expect(got.Recursive).To(BeTrue())
		Expect(got.Update).To(BeTrue())
	})
})
