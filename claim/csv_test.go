package claim

import (
	"strings"
	"testing"
)

func TestReadCSV_BasicSingleAsset(t *testing.T) {
	in := `claimee,asset_1_id,asset_1_amount
ABCDEFGHIJKLMNOPQRSTUVWXYZ234567ABCDEFGHIJKLMNOPQRSTUV,1234,1
`
	got, err := ReadCSV(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("len=%d, want 1", len(got))
	}
	if got[0].Claimee == "" || len(got[0].Assets) != 1 || got[0].Assets[0].AssetID != 1234 {
		t.Fatalf("unexpected spec: %+v", got[0])
	}
}

func TestReadCSV_HeaderNormalisation(t *testing.T) {
	// Mixed case, hyphens, and spaces should all normalise.
	in := `Claimee,Asset-1-ID,Asset 1 Amount,Algo Amount
SOMEADDR,99,2,1000000
`
	got, err := ReadCSV(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("len=%d, want 1", len(got))
	}
	if got[0].Assets[0].AssetID != 99 || got[0].Assets[0].Amount != 2 || got[0].AlgoAmount != 1_000_000 {
		t.Fatalf("normalisation failed: %+v", got[0])
	}
}

func TestReadCSV_FiveSlots(t *testing.T) {
	in := `claimee,asset_1_id,asset_2_id,asset_3_id,asset_4_id,asset_5_id
A,1,2,3,4,5
`
	got, err := ReadCSV(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(got[0].Assets) != 5 {
		t.Fatalf("want 5 slots, got %d", len(got[0].Assets))
	}
	for i, want := range []uint64{1, 2, 3, 4, 5} {
		if got[0].Assets[i].AssetID != want || got[0].Assets[i].Amount != 1 {
			t.Errorf("slot %d: %+v", i, got[0].Assets[i])
		}
	}
}

func TestReadCSV_SkipsBlankClaimee(t *testing.T) {
	in := `claimee,asset_1_id
A,1

B,2
`
	got, err := ReadCSV(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("want 2, got %d", len(got))
	}
}

func TestReadCSV_UnderscoresInNumbers(t *testing.T) {
	in := `claimee,algo_amount
A,1_000_000
`
	got, err := ReadCSV(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if got[0].AlgoAmount != 1_000_000 {
		t.Fatalf("got %d, want 1_000_000", got[0].AlgoAmount)
	}
}

func TestReadCSV_AmountWithoutIDIsError(t *testing.T) {
	in := `claimee,asset_1_id,asset_1_amount
A,,5
`
	_, err := ReadCSV(strings.NewReader(in))
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestReadCSV_MissingClaimeeHeader(t *testing.T) {
	in := `address,asset_1_id
A,1
`
	_, err := ReadCSV(strings.NewReader(in))
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestReadCSV_DeadlineCreatorFee(t *testing.T) {
	in := `claimee,asset_1_id,creator_fee,deadline_unix
A,7,500000,2000000000
`
	got, err := ReadCSV(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if got[0].CreatorFee != 500_000 || got[0].DeadlineUnix != 2_000_000_000 {
		t.Fatalf("got %+v", got[0])
	}
}

func TestReadCSV_AlgoOnly(t *testing.T) {
	// No asset columns at all — pure ALGO claim.
	in := `claimee,algo_amount
A,250000
`
	got, err := ReadCSV(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(got[0].Assets) != 0 || got[0].AlgoAmount != 250_000 {
		t.Fatalf("got %+v", got[0])
	}
}
