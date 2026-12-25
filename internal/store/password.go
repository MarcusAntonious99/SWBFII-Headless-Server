package store

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
)

const (
	argonTime    = 2
	argonMemory  = 19 * 1024 // KiB
	argonThreads = 1
)

// hashSlots keeps a burst of logins from using up the memory.
var hashSlots = make(chan struct{}, 2)

func argon(password string, salt []byte, t, m uint32, p uint8) []byte {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	return argon2.IDKey([]byte(password), salt, t, m, p, 32)
}

func hashPassword(password string) (string, error) {
	if len(password) < 8 || len(password) > 256 {
		return "", errors.New("a password needs 8 to 256 characters")
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	e := base64.RawStdEncoding
	return fmt.Sprintf("argon2id$%d$%d$%d$%s$%s", argonTime, argonMemory, argonThreads,
		e.EncodeToString(salt), e.EncodeToString(argon(password, salt, argonTime, argonMemory, argonThreads))), nil
}

func verifyPassword(hash, password string) bool {
	f := strings.Split(hash, "$")
	if len(f) != 6 || f[0] != "argon2id" || len(password) > 256 {
		return false
	}
	var t, m uint32
	var p uint8
	if _, err := fmt.Sscan(f[1]+" "+f[2]+" "+f[3], &t, &m, &p); err != nil {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(f[4])
	want, err2 := base64.RawStdEncoding.DecodeString(f[5])
	if err1 != nil || err2 != nil {
		return false
	}
	return subtle.ConstantTimeCompare(want, argon(password, salt, t, m, p)) == 1
}

var dummyHash = sync.OnceValue(func() string {
	h, _ := hashPassword("not a real password")
	return h
})
