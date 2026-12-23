package deps

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const (
	locationGoMod = "module example.com/app\n\ngo 1.22\n\nrequire (\n\texample.com/lib v1.2.3\n\texample.com/indirect v0.1.0 // indirect\n)\n"

	// The astral rune in the devDependencies key is 4 UTF-8 bytes but 2 UTF-16 units.
	locationPackageJSON = "{\n  \"name\": \"web\",\n  \"dependencies\": {\n    \"left-pad\": \"1.3.0\"\n  },\n  \"devDependencies\": {\"a😀\": \"1\", \"jest\": \"29.0.0\"}\n}\n"

	locationPOM = `<project>
  <groupId>g</groupId>
  <artifactId>a</artifactId>
  <version>1</version>
  <dependencies>
    <dependency>
      <groupId>org.x</groupId>
      <artifactId>y</artifactId>
      <version>1.0</version>
    </dependency>
  </dependencies>
</project>
`

	locationGradle = "plugins { id 'java' }\ndependencies {\n    implementation 'org.x:y:1.0'\n}\n"

	locationWorkflow = "name: ci\non: push\njobs:\n  build:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n"

	locationPNPMLock = "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      left-pad:\n        specifier: 1.3.0\n        version: 1.3.0\npackages:\n  left-pad@1.3.0:\n    resolution: {integrity: sha512-x}\nsnapshots:\n  left-pad@1.3.0: {}\n"
)

// locationScanDepth keeps scans offline: depth 1 selects the manifest parsers,
// but pnpm lockfile importers nest their dependencies one level deeper.
func locationScanDepth(manager Manager) int {
	if manager == ManagerPNPM {
		return 2
	}
	return 1
}

func scanNodeLocation(dir string, manager Manager, name string) *Location {
	export, err := Scan(context.Background(), dir, Options{Managers: []Manager{manager}, MaxDepth: locationScanDepth(manager), Flat: true, IncludeIndirect: true})
	Expect(err).NotTo(HaveOccurred())
	for _, node := range export.Nodes {
		if node.Name == name {
			return node.Location
		}
	}
	Fail("node " + name + " not found")
	return nil
}

var _ = DescribeTable("direct dependency declaration positions",
	func(files map[string]string, manager Manager, name string, want *Location) {
		dir := GinkgoT().TempDir()
		for file, content := range files {
			writeNodeFixture(dir, file, content)
		}
		Expect(scanNodeLocation(dir, manager, name)).To(Equal(want))
	},
	Entry("go direct require", map[string]string{"go.mod": locationGoMod}, ManagerGo, "example.com/lib",
		&Location{File: "go.mod", StartLine: 6, StartColumn: 2, EndLine: 6, EndColumn: 24}),
	Entry("go indirect require", map[string]string{"go.mod": locationGoMod}, ManagerGo, "example.com/indirect",
		&Location{File: "go.mod", StartLine: 7, StartColumn: 2, EndLine: 7, EndColumn: 29}),
	Entry("package.json dependency", map[string]string{"package.json": locationPackageJSON}, ManagerNPM, "left-pad",
		&Location{File: "package.json", StartLine: 4, StartColumn: 5, EndLine: 4, EndColumn: 24}),
	Entry("package.json after an astral rune counts UTF-16 units", map[string]string{"package.json": locationPackageJSON}, ManagerNPM, "jest",
		&Location{File: "package.json", StartLine: 6, StartColumn: 35, EndLine: 6, EndColumn: 51}),
	Entry("pnpm lockfile dependency points at its package.json", map[string]string{"pnpm-lock.yaml": locationPNPMLock, "package.json": locationPackageJSON}, ManagerPNPM, "left-pad",
		&Location{File: "package.json", StartLine: 4, StartColumn: 5, EndLine: 4, EndColumn: 24}),
	Entry("maven dependency element", map[string]string{"pom.xml": locationPOM}, ManagerMaven, "org.x:y",
		&Location{File: "pom.xml", StartLine: 6, StartColumn: 5, EndLine: 10, EndColumn: 18}),
	Entry("gradle coordinate", map[string]string{"build.gradle": locationGradle}, ManagerGradle, "org.x:y",
		&Location{File: "build.gradle", StartLine: 3, StartColumn: 21, EndLine: 3, EndColumn: 32}),
	Entry("actions uses value", map[string]string{".github/workflows/ci.yml": locationWorkflow}, ManagerActions, "actions/checkout",
		&Location{File: ".github/workflows/ci.yml", StartLine: 7, StartColumn: 15, EndLine: 7, EndColumn: 34}),
)
