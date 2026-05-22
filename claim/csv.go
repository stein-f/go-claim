package claim

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// ReadCSVFile reads a CSV file at path and returns one ClaimSpec per
// data row. The first row is the header. See ReadCSV for column layout.
func ReadCSVFile(path string) ([]ClaimSpec, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ReadCSV(f)
}

// ReadCSV decodes a CSV stream into ClaimSpecs.
//
// Header columns (case-insensitive, any order; underscores or hyphens
// are equivalent):
//
//	claimee           required, base32 Algorand address
//	asset_1_id        optional, slot 1 asset id
//	asset_1_amount    optional, slot 1 amount (defaults to 1 if id set and amount blank)
//	asset_2_id        ...
//	...               up to asset_5_id / asset_5_amount
//	algo_amount       optional, µALGO bundled (default 0)
//	creator_fee       optional, µALGO claimee pays creator on claim (default 0)
//	deadline_unix     optional, claim deadline in Unix seconds (0 = open-ended, default 0)
//
// Rows with a blank `claimee` are skipped silently — handy for
// spreadsheet-driven inputs where blank rows are common.
//
// Blank asset rows (no id) are skipped. An amount without an id is an
// error. An id without an amount defaults to amount 1.
func ReadCSV(r io.Reader) ([]ClaimSpec, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1 // tolerate ragged rows
	cr.TrimLeadingSpace = true

	rows, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read csv: %w", err)
	}
	if len(rows) < 1 {
		return nil, errors.New("csv has no header row")
	}

	header := make(map[string]int, len(rows[0]))
	for i, name := range rows[0] {
		header[normalizeHeader(name)] = i
	}

	claimeeCol, ok := header["claimee"]
	if !ok {
		return nil, errors.New("csv missing required 'claimee' column")
	}

	specs := make([]ClaimSpec, 0, len(rows)-1)
	for ri, row := range rows[1:] {
		if claimeeCol >= len(row) {
			continue
		}
		claimee := strings.TrimSpace(row[claimeeCol])
		if claimee == "" {
			continue
		}

		spec := ClaimSpec{Claimee: claimee}

		for slot := 1; slot <= MaxAssetsPerClaim; slot++ {
			idKey := fmt.Sprintf("asset_%d_id", slot)
			amtKey := fmt.Sprintf("asset_%d_amount", slot)
			idStr := getCol(row, header, idKey)
			amtStr := getCol(row, header, amtKey)
			if idStr == "" && amtStr == "" {
				continue
			}
			if idStr == "" {
				return nil, fmt.Errorf("row %d: %s has amount but no id", ri+2, amtKey)
			}
			id, err := parseUint(idStr)
			if err != nil {
				return nil, fmt.Errorf("row %d: parse %s=%q: %w", ri+2, idKey, idStr, err)
			}
			amount := uint64(1)
			if amtStr != "" {
				amount, err = parseUint(amtStr)
				if err != nil {
					return nil, fmt.Errorf("row %d: parse %s=%q: %w", ri+2, amtKey, amtStr, err)
				}
			}
			spec.Assets = append(spec.Assets, BundleAsset{AssetID: id, Amount: amount})
		}

		if v := getCol(row, header, "algo_amount"); v != "" {
			n, err := parseUint(v)
			if err != nil {
				return nil, fmt.Errorf("row %d: parse algo_amount=%q: %w", ri+2, v, err)
			}
			spec.AlgoAmount = n
		}
		if v := getCol(row, header, "creator_fee"); v != "" {
			n, err := parseUint(v)
			if err != nil {
				return nil, fmt.Errorf("row %d: parse creator_fee=%q: %w", ri+2, v, err)
			}
			spec.CreatorFee = n
		}
		if v := getCol(row, header, "deadline_unix"); v != "" {
			n, err := parseUint(v)
			if err != nil {
				return nil, fmt.Errorf("row %d: parse deadline_unix=%q: %w", ri+2, v, err)
			}
			spec.DeadlineUnix = n
		}

		specs = append(specs, spec)
	}
	return specs, nil
}

func getCol(row []string, header map[string]int, key string) string {
	idx, ok := header[key]
	if !ok || idx >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[idx])
}

// normalizeHeader canonicalises header names. Lowercase, with hyphens
// and spaces replaced by underscores, so a CSV with "Claimee Address"
// or "asset-1-id" still maps to the canonical keys.
func normalizeHeader(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "-", "_")
	s = strings.ReplaceAll(s, " ", "_")
	return s
}

func parseUint(s string) (uint64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	// Allow underscores for readability ("1_000_000") and a leading +
	// sign just in case.
	s = strings.ReplaceAll(s, "_", "")
	s = strings.TrimPrefix(s, "+")
	return strconv.ParseUint(s, 10, 64)
}
