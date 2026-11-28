//go:build devkey

package seal

// Separate, runner-provisioned test trust; never linked into formal releases.
var DevPublicKey string

func configuredKeys() string { return DevPublicKey }

const Development = true
