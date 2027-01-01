package tag

import "crypto/ed25519"

func ed25519PrivateKey(b []byte) ed25519.PrivateKey {
	return ed25519.PrivateKey(b)
}
