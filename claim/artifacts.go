package claim

import (
	_ "embed"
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
