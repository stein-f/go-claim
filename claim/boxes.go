package claim

import (
	"encoding/binary"

	"github.com/algorand/go-algorand-sdk/v2/types"
)

// assetStateBoxName mirrors the contract's BoxMap<AssetID, AssetState>
// key encoding: a 2-byte ASCII prefix ("as") concatenated with the
// asset id as 8 big-endian bytes. The box ref must be supplied on every
// optin / closeOptin / createClaim / claim / cancelClaim call that
// touches the asset.
func assetStateBoxName(assetID uint64) []byte {
	out := make([]byte, 2+8)
	out[0] = 'a'
	out[1] = 's'
	binary.BigEndian.PutUint64(out[2:], assetID)
	return out
}

// boxRefsForAssets builds the BoxReferences slice for a set of asset
// ids. AppIndex 0 references boxes on the appCall's own app — same
// convention the JS client uses.
func boxRefsForAssets(assetIDs []uint64) []types.AppBoxReference {
	refs := make([]types.AppBoxReference, 0, len(assetIDs))
	for _, id := range assetIDs {
		refs = append(refs, types.AppBoxReference{
			AppID: 0,
			Name:  assetStateBoxName(id),
		})
	}
	return refs
}
