package claim

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/algorand/go-algorand-sdk/v2/client/v2/algod"
	"github.com/algorand/go-algorand-sdk/v2/crypto"
	"github.com/algorand/go-algorand-sdk/v2/transaction"
	"github.com/algorand/go-algorand-sdk/v2/types"
)

// DeployResult describes a freshly deployed factory.
type DeployResult struct {
	FactoryAppID   uint64
	FactoryAddress string
	TxID           string
	ConfirmedRound uint64
}

// DeployFactory compiles the embedded ClaimFactory contract and creates a
// brand-new instance on chain, returning its app id. Each caller owns the
// factory they deploy — there is no shared, library-provided deployment.
//
// The deploying account (WithCreator) becomes the factory's admin,
// fee_recipient, and update authority; claim_fee is seeded to
// PlatformFeeDefault. Rotate fee_recipient / claim_fee / admin afterwards
// through the contract's setFeeRecipient / setClaimFee / setAdmin methods.
//
// DeployFactory takes the same Options as New minus WithFactoryAppID
// (there is no app id yet — it mints one). Feed the returned FactoryAppID
// into WithFactoryAppID to construct a Client against the new factory:
//
//	dep, _ := claim.DeployFactory(ctx,
//	    claim.WithNetwork(claim.Testnet),
//	    claim.WithCreator(acct),
//	)
//	cli, _ := claim.New(
//	    claim.WithNetwork(claim.Testnet),
//	    claim.WithFactoryAppID(dep.FactoryAppID),
//	    claim.WithCreator(acct),
//	)
//
// The target algod node must expose /v2/teal/compile; some public nodes
// disable it.
func DeployFactory(ctx context.Context, opts ...Option) (DeployResult, error) {
	o := clientOptions{confirmRounds: 4}
	for _, opt := range opts {
		if err := opt(&o); err != nil {
			return DeployResult{}, err
		}
	}
	if o.creator == nil {
		return DeployResult{}, errors.New("claim.DeployFactory: WithCreator is required")
	}
	if o.signer == nil {
		return DeployResult{}, errors.New("claim.DeployFactory: signer not set (use WithCreator or WithSigner)")
	}

	algodCli := o.algod
	if algodCli == nil {
		if o.algodURL == "" {
			return DeployResult{}, errors.New("claim.DeployFactory: algod not configured (use WithNetwork, WithAlgodURL, or WithAlgod)")
		}
		var err error
		algodCli, err = newAlgodClient(o.algodURL, o.algodToken, o.algodHeaders)
		if err != nil {
			return DeployResult{}, fmt.Errorf("algod client: %w", err)
		}
	}

	spec, err := loadFactorySpec()
	if err != nil {
		return DeployResult{}, err
	}
	method, err := loadMethod("createApplication")
	if err != nil {
		return DeployResult{}, err
	}

	approval, err := compileTEAL(ctx, algodCli, spec.approvalTEAL)
	if err != nil {
		return DeployResult{}, fmt.Errorf("compile approval program: %w", err)
	}
	clear, err := compileTEAL(ctx, algodCli, spec.clearTEAL)
	if err != nil {
		return DeployResult{}, fmt.Errorf("compile clear program: %w", err)
	}

	params, err := algodCli.SuggestedParams().Do(ctx)
	if err != nil {
		return DeployResult{}, fmt.Errorf("suggested params: %w", err)
	}

	atc := transaction.AtomicTransactionComposer{}
	if err := atc.AddMethodCall(transaction.AddMethodCallParams{
		AppID:           0, // 0 ⇒ application creation
		OnComplete:      types.NoOpOC,
		Method:          method,
		Sender:          o.creator.Address,
		Signer:          o.signer,
		SuggestedParams: params,
		ApprovalProgram: approval,
		ClearProgram:    clear,
		GlobalSchema:    types.StateSchema{NumUint: spec.globalUints, NumByteSlice: spec.globalBytes},
		LocalSchema:     types.StateSchema{NumUint: spec.localUints, NumByteSlice: spec.localBytes},
		ExtraPages:      programExtraPages(len(approval) + len(clear)),
	}); err != nil {
		return DeployResult{}, fmt.Errorf("add createApplication call: %w", err)
	}

	ret, err := atc.Execute(algodCli, ctx, o.confirmRounds)
	if err != nil {
		return DeployResult{}, fmt.Errorf("execute createApplication: %w", err)
	}
	if len(ret.MethodResults) == 0 {
		return DeployResult{}, errors.New("deploy returned no method results")
	}
	appID := ret.MethodResults[0].TransactionInfo.ApplicationIndex
	if appID == 0 {
		return DeployResult{}, errors.New("deploy confirmed but algod reported no created app id")
	}

	res := DeployResult{
		FactoryAppID:   appID,
		FactoryAddress: crypto.GetApplicationAddress(appID).String(),
		ConfirmedRound: ret.ConfirmedRound,
	}
	if len(ret.TxIDs) > 0 {
		res.TxID = ret.TxIDs[0]
	}
	return res, nil
}

// compileTEAL assembles TEAL source via algod's compiler and returns the
// program bytes. The node must expose /v2/teal/compile.
func compileTEAL(ctx context.Context, c *algod.Client, src []byte) ([]byte, error) {
	resp, err := c.TealCompile(src).Do(ctx)
	if err != nil {
		return nil, err
	}
	prog, err := base64.StdEncoding.DecodeString(resp.Result)
	if err != nil {
		return nil, fmt.Errorf("decode compiled program: %w", err)
	}
	return prog, nil
}

// programExtraPages returns the ExtraProgramPages a create txn must declare
// to fit a combined approval+clear byte length. Each page holds 2048
// bytes; one page is included by default, so extra = ceil(total/2048) - 1.
func programExtraPages(total int) uint32 {
	const page = 2048
	if total <= page {
		return 0
	}
	return uint32((total+page-1)/page - 1)
}
