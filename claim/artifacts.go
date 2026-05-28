package claim

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/algorand/go-algorand-sdk/v2/abi"
)

//go:embed internal/artifacts/ClaimFactory.arc32.json
var arc32JSON []byte

//go:embed internal/artifacts/ClaimFactory.arc4.json
var arc4JSON []byte

// FactoryARC32 returns the raw ARC-32 application spec JSON for the
// ClaimFactory contract. Useful for callers that want to introspect
// state schemas or compare against a deployed contract.
func FactoryARC32() []byte { return arc32JSON }

// FactoryARC4 returns the raw ARC-4 contract JSON for the ClaimFactory.
func FactoryARC4() []byte { return arc4JSON }

// factorySpec is the slice of the embedded ARC-32 spec needed to deploy a
// fresh factory: the assembler-ready TEAL programs and the state schema
// the create txn must declare. Sourced from the spec (not hardcoded) so
// it can't drift from the embedded contract.
type factorySpec struct {
	approvalTEAL []byte
	clearTEAL    []byte
	globalUints  uint64
	globalBytes  uint64
	localUints   uint64
	localBytes   uint64
}

// loadFactorySpec parses the embedded ARC-32 spec into the pieces
// DeployFactory needs. The source programs are base64-encoded TEAL text;
// they still need assembling via algod's compiler before deploy.
func loadFactorySpec() (factorySpec, error) {
	var raw struct {
		Source struct {
			Approval string `json:"approval"`
			Clear    string `json:"clear"`
		} `json:"source"`
		State struct {
			Global struct {
				NumByteSlices uint64 `json:"num_byte_slices"`
				NumUints      uint64 `json:"num_uints"`
			} `json:"global"`
			Local struct {
				NumByteSlices uint64 `json:"num_byte_slices"`
				NumUints      uint64 `json:"num_uints"`
			} `json:"local"`
		} `json:"state"`
	}
	if err := json.Unmarshal(arc32JSON, &raw); err != nil {
		return factorySpec{}, fmt.Errorf("parse arc32 spec: %w", err)
	}
	approval, err := base64.StdEncoding.DecodeString(raw.Source.Approval)
	if err != nil {
		return factorySpec{}, fmt.Errorf("decode approval source: %w", err)
	}
	clear, err := base64.StdEncoding.DecodeString(raw.Source.Clear)
	if err != nil {
		return factorySpec{}, fmt.Errorf("decode clear source: %w", err)
	}
	return factorySpec{
		approvalTEAL: approval,
		clearTEAL:    clear,
		globalUints:  raw.State.Global.NumUints,
		globalBytes:  raw.State.Global.NumByteSlices,
		localUints:   raw.State.Local.NumUints,
		localBytes:   raw.State.Local.NumByteSlices,
	}, nil
}

type abiContract struct {
	Methods []json.RawMessage `json:"methods"`
}

func loadMethod(name string) (abi.Method, error) {
	var c abiContract
	if err := json.Unmarshal(arc4JSON, &c); err != nil {
		return abi.Method{}, fmt.Errorf("parse arc4 spec: %w", err)
	}
	for _, raw := range c.Methods {
		m, err := abi.MethodFromSignature(methodSignatureFromJSON(raw))
		if err != nil {
			continue
		}
		if m.Name == name {
			return m, nil
		}
	}
	return abi.Method{}, fmt.Errorf("method %q not found in arc4 spec", name)
}

// methodSignatureFromJSON extracts a `name(arg1Type,arg2Type)returnType`
// signature from an ARC-4 method JSON entry. We don't use the SDK's
// AppSpec loader because the canonical signature is sufficient to
// rehydrate an abi.Method via MethodFromSignature, and it avoids
// pulling in an extra spec-parsing dependency.
func methodSignatureFromJSON(raw json.RawMessage) string {
	var m struct {
		Name    string `json:"name"`
		Args    []struct {
			Type string `json:"type"`
		} `json:"args"`
		Returns struct {
			Type string `json:"type"`
		} `json:"returns"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	sig := m.Name + "("
	for i, a := range m.Args {
		if i > 0 {
			sig += ","
		}
		sig += a.Type
	}
	sig += ")" + m.Returns.Type
	return sig
}
