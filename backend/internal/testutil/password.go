package testutil

import "golang.org/x/crypto/bcrypt"

// PasswordHash hashes the password of a test user at the lowest cost. The real
// cost takes seconds under the race detector, once here and again at sign-in.
func PasswordHash(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	return string(hash), err
}
