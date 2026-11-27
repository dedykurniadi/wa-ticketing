// Package wabackup mendekripsi backup WhatsApp Android (msgstore.db.crypt15) dan membaca pesannya.
package wabackup

import (
	"bytes"
	"compress/zlib"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

// MaxEncryptedBytes membatasi berkas yang dimuat ke memori (dekripsi GCM dilakukan di memori).
const MaxEncryptedBytes = 2 << 30

// ParseKey menerima kunci 64 karakter hex (spasi/baris baru diabaikan).
func ParseKey(s string) ([]byte, error) {
	s = strings.Join(strings.Fields(s), "")
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		return nil, errors.New("kunci harus 64 karakter hex (32 byte)")
	}
	return b, nil
}

// deriveKey: HKDF-like milik WhatsApp (crypt15) untuk "backup encryption".
func deriveKey(root []byte) []byte {
	ext := hmac.New(sha256.New, make([]byte, 32))
	ext.Write(root)
	prk := ext.Sum(nil)
	h := hmac.New(sha256.New, prk)
	h.Write([]byte("backup encryption"))
	h.Write([]byte{1})
	return h.Sum(nil)
}

// readIV mengurai header: [ukuran protobuf][opsional 0x01][protobuf BackupPrefix][data...].
func readIV(data []byte) (iv []byte, off int, err error) {
	if len(data) < 2 {
		return nil, 0, errors.New("berkas terlalu pendek")
	}
	size := int(data[0])
	off = 1
	if data[off] == 1 { // penanda tabel fitur
		off++
	}
	if size == 0 || off+size > len(data) {
		return nil, 0, errors.New("header backup tidak valid (bukan crypt15?)")
	}
	iv, err = findC15IV(data[off : off+size])
	if err != nil {
		return nil, 0, err
	}
	return iv, off + size, nil
}

// findC15IV: BackupPrefix.c15_iv (field 3) -> C15_IV.IV (field 1, bytes).
func findC15IV(msg []byte) ([]byte, error) {
	for len(msg) > 0 {
		tag, n := uvarint(msg)
		if n == 0 {
			return nil, errors.New("protobuf rusak")
		}
		msg = msg[n:]
		field, wire := tag>>3, tag&7
		switch wire {
		case 0:
			_, n = uvarint(msg)
			if n == 0 {
				return nil, errors.New("protobuf rusak")
			}
			msg = msg[n:]
		case 2:
			l, n := uvarint(msg)
			if n == 0 || uint64(len(msg)-n) < l {
				return nil, errors.New("protobuf rusak")
			}
			body := msg[n : n+int(l)]
			msg = msg[n+int(l):]
			switch field {
			case 3:
				iv, err := innerIV(body)
				if err != nil {
					return nil, err
				}
				return iv, nil
			case 2:
				return nil, errors.New("ini backup crypt12/14, bukan crypt15")
			}
		case 1:
			if len(msg) < 8 {
				return nil, errors.New("protobuf rusak")
			}
			msg = msg[8:]
		case 5:
			if len(msg) < 4 {
				return nil, errors.New("protobuf rusak")
			}
			msg = msg[4:]
		default:
			return nil, errors.New("protobuf rusak")
		}
	}
	return nil, errors.New("IV tidak ditemukan di header (bukan crypt15?)")
}

func innerIV(b []byte) ([]byte, error) {
	for len(b) > 0 {
		tag, n := uvarint(b)
		if n == 0 {
			break
		}
		b = b[n:]
		if tag&7 != 2 {
			return nil, errors.New("header IV tidak dikenal")
		}
		l, n := uvarint(b)
		if n == 0 || uint64(len(b)-n) < l {
			break
		}
		v := b[n : n+int(l)]
		b = b[n+int(l):]
		if tag>>3 == 1 {
			if len(v) != 16 {
				return nil, fmt.Errorf("panjang IV %d, seharusnya 16", len(v))
			}
			return v, nil
		}
	}
	return nil, errors.New("IV tidak ditemukan")
}

func uvarint(b []byte) (uint64, int) {
	var x uint64
	for i := 0; i < len(b) && i < 10; i++ {
		x |= uint64(b[i]&0x7f) << (7 * uint(i))
		if b[i] < 0x80 {
			return x, i + 1
		}
	}
	return 0, 0
}

// Decrypt membaca backup crypt15 dari r, memverifikasi tag GCM, dan menulis database SQLite ke w.
// Kunci yang salah atau berkas rusak menghasilkan galat (tidak ada keluaran sebagian yang dianggap valid).
func Decrypt(r io.Reader, rootKey []byte, w io.Writer) error {
	if len(rootKey) != 32 {
		return errors.New("kunci harus 32 byte")
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxEncryptedBytes+1))
	if err != nil {
		return err
	}
	if len(data) > MaxEncryptedBytes {
		return errors.New("berkas terlalu besar")
	}
	iv, off, err := readIV(data)
	if err != nil {
		return err
	}
	// akhir berkas: tag GCM (16) + checksum MD5 (16)
	if len(data)-off < 32+1 {
		return errors.New("berkas terpotong")
	}
	body, tag := data[off:len(data)-32], data[len(data)-32:len(data)-16]
	block, err := aes.NewCipher(deriveKey(rootKey))
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCMWithNonceSize(block, 16)
	if err != nil {
		return err
	}
	// Open mengharapkan ciphertext||tag
	plain, err := gcm.Open(nil, iv, append(body[:len(body):len(body)], tag...), nil)
	if err != nil {
		return errors.New("dekripsi gagal: kunci salah, berkas rusak, atau backup multi-file")
	}
	zr, err := zlib.NewReader(bytes.NewReader(plain))
	if err != nil {
		return fmt.Errorf("hasil dekripsi bukan data zlib (kunci salah?): %w", err)
	}
	defer zr.Close()
	if _, err := io.Copy(w, zr); err != nil {
		return fmt.Errorf("dekompresi: %w", err)
	}
	return nil
}
