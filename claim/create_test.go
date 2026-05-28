package claim

import (
	"strings"
	"testing"

	"github.com/algorand/go-algorand-sdk/v2/crypto"
)

// dummyAddress returns a freshly-minted but valid Algorand address.
// We avoid hard-coding a string constant because the SDK rejects any
// address with a bad checksum, and a fresh keypair always carries one.
func dummyAddress(t *testing.T) string {
	t.Helper()
	acct := crypto.GenerateAccount()
	return acct.Address.String()
}

func TestValidateSpec_EmptyBundle(t *testing.T) {
	err := validateSpec(ClaimSpec{Claimee: dummyAddress(t)})
	if err == nil || !strings.Contains(err.Error(), "bundle must have") {
		t.Fatalf("expected empty-bundle error, got %v", err)
	}
}

func TestValidateSpec_DuplicateAssets(t *testing.T) {
	err := validateSpec(ClaimSpec{
		Claimee: dummyAddress(t),
		Assets: []BundleAsset{
			{AssetID: 1, Amount: 1},
			{AssetID: 1, Amount: 1},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "duplicate asset") {
		t.Fatalf("expected duplicate-asset error, got %v", err)
	}
}

func TestValidateSpec_ZeroAmount(t *testing.T) {
	err := validateSpec(ClaimSpec{
		Claimee: dummyAddress(t),
		Assets:  []BundleAsset{{AssetID: 7, Amount: 0}},
	})
	if err == nil || !strings.Contains(err.Error(), "Amount is zero") {
		t.Fatalf("expected zero-amount error, got %v", err)
	}
}

func TestValidateSpec_TooManyAssets(t *testing.T) {
	assets := make([]BundleAsset, 6)
	for i := range assets {
		assets[i] = BundleAsset{AssetID: uint64(i + 1), Amount: 1}
	}
	err := validateSpec(ClaimSpec{Claimee: dummyAddress(t), Assets: assets})
	if err == nil || !strings.Contains(err.Error(), "too many assets") {
		t.Fatalf("expected too-many-assets error, got %v", err)
	}
}

func TestValidateSpec_InvalidClaimee(t *testing.T) {
	err := validateSpec(ClaimSpec{
		Claimee: "not-a-real-address",
		Assets:  []BundleAsset{{AssetID: 1, Amount: 1}},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid claimee") {
		t.Fatalf("expected invalid-claimee error, got %v", err)
	}
}

func TestValidateSpec_AlgoOnlyOK(t *testing.T) {
	err := validateSpec(ClaimSpec{
		Claimee:    dummyAddress(t),
		AlgoAmount: 1_000_000,
	})
	if err != nil {
		t.Fatalf("algo-only bundle should be valid, got %v", err)
	}
}

func TestValidateSpec_BundleOfFive(t *testing.T) {
	err := validateSpec(ClaimSpec{
		Claimee: dummyAddress(t),
		Assets: []BundleAsset{
			{AssetID: 1, Amount: 1},
			{AssetID: 2, Amount: 100},
			{AssetID: 3, Amount: 1},
			{AssetID: 4, Amount: 50},
			{AssetID: 5, Amount: 1},
		},
	})
	if err != nil {
		t.Fatalf("5-asset bundle should be valid, got %v", err)
	}
}

func TestPlanCost_TotalSumsFields(t *testing.T) {
	c := PlanCost{
		PlatformFee:  100,
		LockedMBR:    200,
		ChildFunding: 300,
		AlgoBundle:   400,
	}
	if got := c.Total(); got != 1000 {
		t.Fatalf("Total: got %d, want 1000", got)
	}
}

func TestLoadMethod_KnownMethods(t *testing.T) {
	// Smoke check that the embedded ARC4 spec parses and the methods
	// the library calls actually exist with the expected signatures.
	for _, name := range []string{"createApplication", "optin", "closeOptin", "createClaim", "claim", "cancelClaim", "noop", "setClaimFee", "setFeeRecipient", "setAdmin", "withdrawFees"} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadMethod(name); err != nil {
				t.Fatalf("loadMethod(%q): %v", name, err)
			}
		})
	}
}
