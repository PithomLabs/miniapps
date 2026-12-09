package agentapi

import (
	"fmt"

	"github.com/PithomLabs/miniapps/distance/core/digests"
)

// resolveBlob serves verified corpus bytes for a pack row's blob
// reference pinned to an expected digest. Both the reference format
// and the digest binding are re-validated here (defense in depth:
// a row pointing outside the corpus, or at different content than
// the run pinned, refuses loudly instead of serving).
func resolveBlob(blobRef, digest string) ([]byte, error) {
	got, err := digests.ParseBlobRef(blobRef)
	if err != nil {
		return nil, err
	}
	if got != digest {
		return nil, fmt.Errorf("%w: ref pins %s, run pins %s",
			digests.ErrCorruptBlob, got, digest)
	}
	return digests.Resolve(digest)
}
