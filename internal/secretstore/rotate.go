package secretstore

import (
	"context"
	"fmt"
	"log/slog"

	"clawbench/internal/store"
)

// Rotate generates a new master key, re-encrypts every stored credential under
// it, and then removes the old key from disk. It is the thing to do when the
// key file may have leaked: afterwards the old key opens nothing that is still
// stored. It returns how many credentials were re-encrypted.
//
// The steps are ordered so that an interruption at any point leaves every
// credential readable:
//
//  1. the new key is written as active with the old one kept as a retired key
//     (rows are still old-key ciphertexts, which the retired key opens);
//  2. every row is re-encrypted inside one transaction (mixed ciphertexts, both
//     keys accepted);
//  3. only after the commit is the retired key dropped from the file.
//
// If step 2 fails the transaction is rolled back and the original key file is
// put back, so a failed rotation changes nothing. If step 3 fails the old key
// stays listed as retired — nothing is lost and running Rotate again finishes
// the job.
func Rotate() (int, error) {
	// Write lock for the whole rotation: no encrypt/decrypt may run against a
	// key set that is half-way through this transition.
	keyMu.Lock()
	defer keyMu.Unlock()

	path, err := keyFilePath()
	if err != nil {
		return 0, err
	}
	current, err := loadKeySet()
	if err != nil {
		return 0, err
	}

	newKey, err := newKeyBytes()
	if err != nil {
		return 0, err
	}

	// Step 1: stage the new key, keep the old one available for decryption.
	staged := keySet{Active: encodeKey(newKey), Retired: current.encodedKeys()}
	err = writeKeySet(path, staged)
	if err != nil {
		return 0, err
	}

	// Step 2: re-encrypt every row in one transaction.
	rotated, err := reencryptAll(staged, newKey)
	if err != nil {
		if restoreErr := writeKeySet(path, current); restoreErr != nil {
			// The staged file still lists the old key as retired, so every row
			// stays readable; the next rotation starts from this state.
			slog.Error("failed to restore the master key file after a failed rotation",
				"err", restoreErr)
		}
		return 0, err
	}

	// Step 3: drop the retired keys — the old key is gone from disk.
	if err := writeKeySet(path, keySet{Active: encodeKey(newKey)}); err != nil {
		return rotated, fmt.Errorf("credentials were re-encrypted but the old key could not be removed from the key file: %w", err)
	}
	return rotated, nil
}

// reencryptAll decrypts every row with any key in ks and writes it back sealed
// with newActive, inside one transaction. Callers must hold keyMu for writing.
func reencryptAll(ks keySet, newActive []byte) (int, error) {
	tx, err := store.WriteBegin()
	if err != nil {
		return 0, err
	}
	// WriteBegin leaves the write mutex held; Commit/Rollback does not release
	// it (see store.WriteBegin). Deferred in this order so the lock is always
	// released, including on the panic path.
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }() // no-op once committed

	// Read every row to completion BEFORE issuing updates: an open *sql.Rows
	// holds the transaction's only connection, so a concurrent Exec on the
	// same tx would fail (or deadlock) while the cursor is open.
	ctx := context.Background()
	type row struct{ name, value string }
	all, err := func() ([]row, error) {
		rows, qErr := tx.QueryContext(ctx, `SELECT name, value FROM secrets ORDER BY name`)
		if qErr != nil {
			return nil, qErr
		}
		defer func() { _ = rows.Close() }()
		var out []row
		for rows.Next() {
			var r row
			if sErr := rows.Scan(&r.name, &r.value); sErr != nil {
				return nil, sErr
			}
			out = append(out, r)
		}
		if eErr := rows.Err(); eErr != nil {
			return nil, eErr
		}
		return out, nil
	}()
	if err != nil {
		return 0, err
	}

	for _, r := range all {
		plain, dErr := decryptKeySet(r.value, ks)
		if dErr != nil {
			return 0, fmt.Errorf("decrypt secret %q: %w", r.name, dErr)
		}
		enc, eErr := encryptWithKey(plain, newActive)
		if eErr != nil {
			return 0, eErr
		}
		if _, uErr := tx.ExecContext(ctx, `UPDATE secrets SET value = ? WHERE name = ?`, enc, r.name); uErr != nil {
			return 0, uErr
		}
	}

	// Every UPDATE incremented updated_at through the schema's default only on
	// insert; the timestamp here has always meant "value or description last
	// changed", and re-encrypting does not change the value, so it is left as
	// it was (no updated_at in the UPDATE above on purpose).
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(all), nil
}
