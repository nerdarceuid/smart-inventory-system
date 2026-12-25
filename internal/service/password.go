package service

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	argonMemory       uint32 = 64 * 1024 // 64 MiB
	argonTime         uint32 = 3
	argonThreads      uint8  = 4
	argonKeyLen       uint32 = 32
	argonSaltLen             = 16
	maxPasswordBytes         = 1024
	maxArgonMemoryKiB        = 256 * 1024 // 256 MiB upper bound against malformed PHC DoS
	maxArgonTimeCost         = 16
)

var dummySalt = []byte("smart-inv-dummy!")

// HashPassword hashes plaintext using Argon2id with a unique 16-byte random salt in PHC format.
func HashPassword(plain string) (string, error) {
	if len(plain) == 0 || len(plain) > maxPasswordBytes {
		return "", fmt.Errorf("password length must be between 1 and %d bytes: %w", maxPasswordBytes, ErrValidation)
	}

	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate argon2id salt: %w", err)
	}

	hash := argon2.IDKey([]byte(plain), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	b64Salt := base64.RawStdEncoding.EncodeToString(salt)
	b64Hash := base64.RawStdEncoding.EncodeToString(hash)

	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads, b64Salt, b64Hash), nil
}

// VerifyPassword compares a plaintext password against a PHC-formatted Argon2id hash in constant time.
func VerifyPassword(plain, encodedHash string) (bool, error) {
	if len(plain) > maxPasswordBytes {
		DummyVerify("oversized-password-guard")
		return false, nil
	}
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, fmt.Errorf("invalid argon2id hash format")
	}

	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, fmt.Errorf("unsupported argon2id version")
	}

	var memory, timeCost uint32
	var threads uint8
	if err := parseArgonParams(parts[3], &memory, &timeCost, &threads); err != nil {
		return false, err
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, fmt.Errorf("decode argon2id salt: %w", err)
	}
	expectedHash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, fmt.Errorf("decode argon2id hash: %w", err)
	}
	if len(expectedHash) == 0 || len(expectedHash) > 128 {
		return false, fmt.Errorf("invalid argon2id key length")
	}

	computed := argon2.IDKey([]byte(plain), salt, timeCost, memory, threads, uint32(len(expectedHash)))
	return subtle.ConstantTimeCompare(computed, expectedHash) == 1, nil
}

// DummyVerify performs an Argon2id computation to equalize timing when a login email does not exist.
func DummyVerify(plain string) {
	if len(plain) > maxPasswordBytes {
		plain = plain[:maxPasswordBytes]
	}
	_ = argon2.IDKey([]byte(plain), dummySalt, argonTime, argonMemory, argonThreads, argonKeyLen)
}

func parseArgonParams(raw string, memory, timeCost *uint32, threads *uint8) error {
	for _, kv := range strings.Split(raw, ",") {
		pair := strings.SplitN(kv, "=", 2)
		if len(pair) != 2 {
			return fmt.Errorf("malformed argon2id parameter %q", kv)
		}
		val, err := strconv.ParseUint(pair[1], 10, 32)
		if err != nil || val == 0 {
			return fmt.Errorf("invalid argon2id parameter %q", kv)
		}
		switch pair[0] {
		case "m":
			if val > maxArgonMemoryKiB {
				return fmt.Errorf("argon2id memory cost out of safe bounds")
			}
			*memory = uint32(val)
		case "t":
			if val > maxArgonTimeCost {
				return fmt.Errorf("argon2id time cost out of safe bounds")
			}
			*timeCost = uint32(val)
		case "p":
			if val > 255 {
				return fmt.Errorf("argon2id parallelism out of range")
			}
			*threads = uint8(val)
		default:
			return fmt.Errorf("unknown argon2id parameter %q", pair[0])
		}
	}
	if *memory == 0 || *timeCost == 0 || *threads == 0 {
		return fmt.Errorf("missing argon2id parameters")
	}
	return nil
}
