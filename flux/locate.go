package flux

import (
	"strings"

	"github.com/flanksource/repomap/kubernetes"
)

type fileLocation struct {
	file string
	line int
	ref  kubernetes.KubernetesRef
}

// fileIndex finds where a rendered object is written in the repository.
type fileIndex struct {
	byName map[string][]fileLocation
}

func newFileIndex(repo string) (*fileIndex, error) {
	index := &fileIndex{byName: map[string][]fileLocation{}}
	err := walkYAML(repo, func(file string, content []byte) error {
		docs, _ := kubernetes.ParseYAMLDocuments(string(content))
		for _, doc := range docs {
			ref := kubernetes.ExtractKubernetesRef(doc)
			ref.StartLine, ref.EndLine = doc.StartLine, doc.EndLine
			if ref.Kind != "" && ref.Name != "" {
				key := ref.Kind + "/" + ref.Name
				index.byName[key] = append(index.byName[key], fileLocation{file, doc.StartLine, ref})
			}
		}
		return nil
	})
	return index, err
}

// locate returns the file and line of the object with the given ID. Several
// files can declare the same name, for different clusters, so one under source
// wins and an ambiguous match returns nothing.
func (i *fileIndex) locate(id, source string) (string, int) {
	if found := i.find(id, source); found != nil {
		return found.file, found.line
	}
	return "", 0
}

func (i *fileIndex) find(id, source string) *fileLocation {
	parts := strings.Split(id, "/")
	if len(parts) != 3 {
		return nil
	}
	candidates := i.byName[parts[0]+"/"+parts[2]]
	var under []fileLocation
	for _, candidate := range candidates {
		if source != "" && strings.HasPrefix(candidate.file, strings.TrimSuffix(source, "/")+"/") {
			under = append(under, candidate)
		}
	}
	if len(under) > 0 {
		return &under[0]
	}
	if len(candidates) == 1 {
		return &candidates[0]
	}
	return nil
}
