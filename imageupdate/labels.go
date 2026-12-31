package imageupdate

import (
	"context"
	"fmt"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// LabelResolver reads an image's manifest digest and OCI labels from its
// registry, authenticating via the local Docker credential store. It is used by
// the deps recursion to discover an image's source repository
// (org.opencontainers.image.source) and declared base image
// (org.opencontainers.image.base.name/base.digest).
type LabelResolver struct {
	creds CredentialResolver
}

// NewLabelResolver returns a LabelResolver wired to the local Docker keychain.
func NewLabelResolver() *LabelResolver {
	return &LabelResolver{creds: NewKeychainResolver()}
}

// Labels resolves the manifest digest and OCI labels for an image reference of
// the form registry/repo:tag[@digest].
func (l *LabelResolver) Labels(ctx context.Context, ref string) (digest string, labels map[string]string, err error) {
	// ParseReference preserves digest pins, including tag@digest references.
	target, err := name.ParseReference(ref)
	if err != nil {
		return "", nil, fmt.Errorf("parse reference %s: %w", ref, err)
	}

	auth, err := l.creds.Resolve(ctx, target.Context().RegistryStr())
	if err != nil {
		return "", nil, err
	}
	remoteImage, err := remote.Image(target, remote.WithContext(ctx), remote.WithAuth(auth))
	if err != nil {
		return "", nil, fmt.Errorf("manifest for %s: %w", target, err)
	}
	manifestDigest, err := remoteImage.Digest()
	if err != nil {
		return "", nil, fmt.Errorf("digest for %s: %w", target, err)
	}
	config, err := remoteImage.ConfigFile()
	if err != nil {
		return "", nil, fmt.Errorf("config for %s: %w", target, err)
	}
	return manifestDigest.String(), config.Config.Labels, nil
}
