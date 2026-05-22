package claim

import "testing"

func TestCostFor_TotalMatchesUIFormula(t *testing.T) {
	// Mirror constants from db-market-ui/src/lib/composable_claim/constants.ts.
	// Any drift here would silently mis-fund createClaim's pmt and
	// the contract's verifyPayTxn would reject the group on chain.
	const (
		globalMinBalance     uint64 = 100_000
		assetOptInMinBalance uint64 = 100_000
		childSchemaMBR       uint64 = 28_500*13 + 50_000*2
	)
	expectedLocked := globalMinBalance + childSchemaMBR

	if claimLockedAmount != expectedLocked {
		t.Fatalf("claimLockedAmount drift: got %d, want %d", claimLockedAmount, expectedLocked)
	}

	cases := []struct {
		name        string
		slots       uint64
		algo        uint64
		platformFee uint64
		wantTotal   uint64
	}{
		{
			name:        "single asset default fee",
			slots:       1,
			algo:        0,
			platformFee: PlatformFeeDefault,
			wantTotal:   PlatformFeeDefault + expectedLocked + (globalMinBalance + 1*assetOptInMinBalance) + 0,
		},
		{
			name:        "five assets + algo",
			slots:       5,
			algo:        1_000_000,
			platformFee: PlatformFeeDefault,
			wantTotal:   PlatformFeeDefault + expectedLocked + (globalMinBalance + 5*assetOptInMinBalance) + 1_000_000,
		},
		{
			name:        "algo-only (no slots)",
			slots:       0,
			algo:        500_000,
			platformFee: PlatformFeeDefault,
			wantTotal:   PlatformFeeDefault + expectedLocked + globalMinBalance + 500_000,
		},
		{
			name:        "fee rotated to 0",
			slots:       2,
			algo:        0,
			platformFee: 0,
			wantTotal:   expectedLocked + (globalMinBalance + 2*assetOptInMinBalance),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CostFor(tc.slots, tc.algo, tc.platformFee).Total()
			if got != tc.wantTotal {
				t.Fatalf("Total: got %d, want %d", got, tc.wantTotal)
			}
		})
	}
}

func TestOptinPmt_MatchesUIValue(t *testing.T) {
	// UI: ASSET_OPT_IN_MIN_BALANCE + ASSET_STATE_BOX_MBR = 100_000 + 22_500
	const want uint64 = 122_500
	if OptinPmt != want {
		t.Fatalf("OptinPmt: got %d, want %d", OptinPmt, want)
	}
}
