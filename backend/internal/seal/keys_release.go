//go:build !devkey

package seal

func configuredKeys() string { return PublicKeys }

const Development = false
