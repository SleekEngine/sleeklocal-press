package runtimes

// TrustedPublicKeys embeds TWO Minisign Ed25519 public keys (current + spare)
// for zero-breakage key rotation.
// Private keys live strictly offline / in gitignored .local/keys/.
var TrustedPublicKeys = []string{
	"RWRKpg5epDxpRdlCv59sFNRs0b9jGNQBScyqK/fj1eA/Z4qvzNbKu3Kx", // Key 1: current signing key
	"RWSCWyh30jaEhdErtEMDaB7VPbUyHuCxYXIUV7u1S+JtE3XaT6Nb/PVJ", // Key 2: spare rotation key
}
