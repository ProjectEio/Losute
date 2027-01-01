package fec

import (
	"errors"
)

var (
	ErrInvalidParams = errors.New("fec: invalid data/parity shard count")
	ErrTooFewShards  = errors.New("fec: not enough shards to reconstruct")
	ErrShardSize     = errors.New("fec: mismatched shard sizes")
)

// RSCoder implements systematic Reed-Solomon erasure coding over GF(2^8)
// using a Cauchy matrix so any K out of K+M shards can reconstruct all K data shards.
type RSCoder struct {
	DataShards   int
	ParityShards int
	TotalShards  int
	// encMatrix has dimensions TotalShards x DataShards.
	// Top DataShards rows form the identity matrix; bottom ParityShards rows form a Cauchy matrix.
	encMatrix [][]byte
}

// NewRSCoder builds a systematic Reed-Solomon coder for K data shards and M parity shards.
func NewRSCoder(dataShards, parityShards int) (*RSCoder, error) {
	if dataShards <= 0 || parityShards < 0 || dataShards > 255-parityShards {
		return nil, ErrInvalidParams
	}
	total := dataShards + parityShards
	mat := make([][]byte, total)
	for r := 0; r < dataShards; r++ {
		row := make([]byte, dataShards)
		row[r] = 1
		mat[r] = row
	}
	// Cauchy matrix for parity rows: A[i, j] = 1 / (x_i ^ y_j)
	// Choose x_i = dataShards + i, y_j = j (all distinct in GF(2^8) since total <= 255).
	for i := 0; i < parityShards; i++ {
		row := make([]byte, dataShards)
		xi := byte(dataShards + i)
		for j := 0; j < dataShards; j++ {
			yj := byte(j)
			row[j] = gfInv(xi ^ yj)
		}
		mat[dataShards+i] = row
	}
	return &RSCoder{
		DataShards:   dataShards,
		ParityShards: parityShards,
		TotalShards:  total,
		encMatrix:    mat,
	}, nil
}

// EncodeParityInto writes directly to caller-owned, disjoint frame payloads.
func (c *RSCoder) EncodeParityInto(data, parity [][]byte) error {
	if len(data) != c.DataShards || len(parity) != c.ParityShards {
		return ErrInvalidParams
	}
	for _, group := range [2][][]byte{data, parity} {
		for _, shard := range group {
			if len(shard) != len(data[0]) {
				return ErrShardSize
			}
		}
	}
	for p, out := range parity {
		clear(out)
		for j, coeff := range c.encMatrix[c.DataShards+p] {
			gfAddMulSlice(out, data[j], coeff)
		}
	}
	return nil
}

// ReconstructInto permits out[i] to alias shards[i]. All other input and
// output ranges must be disjoint. Missing inputs are represented by nil.
func (c *RSCoder) ReconstructInto(shards, out [][]byte) error {
	if len(shards) != c.TotalShards || len(out) != c.DataShards {
		return ErrInvalidParams
	}
	var available [255]byte
	count, missing := 0, 0
	for i, shard := range shards {
		if shard == nil {
			continue
		}
		if len(shard) != len(out[0]) {
			return ErrShardSize
		}
		if count < c.DataShards {
			available[count] = byte(i)
			count++
		}
	}
	if count < c.DataShards {
		return ErrTooFewShards
	}
	lost := 0
	for i, dst := range out {
		if len(dst) != len(out[0]) {
			return ErrShardSize
		}
		if shards[i] == nil {
			missing++
			lost = i
		}
	}
	for i, dst := range out {
		if shards[i] != nil {
			copy(dst, shards[i])
		}
	}
	if missing == 0 {
		return nil
	}
	if missing == 1 {
		// Solve a single parity equation directly. This avoids allocating
		// and inverting a matrix for the common 2+1 loss case.
		parity := available[count-1]
		row := c.encMatrix[parity]
		scale := gfInv(row[lost])
		dst := out[lost]
		clear(dst)
		gfAddMulSlice(dst, shards[parity], scale)
		for j, coeff := range row {
			if j != lost {
				gfAddMulSlice(dst, shards[j], gfMul(coeff, scale))
			}
		}
		return nil
	}
	sub := make([][]byte, count)
	for r, idx := range available[:count] {
		sub[r] = c.encMatrix[idx]
	}
	inv, err := invertMatrix(sub)
	if err != nil {
		return err
	}
	for r, dst := range out {
		if shards[r] != nil {
			continue
		}
		clear(dst)
		for col, idx := range available[:count] {
			gfAddMulSlice(dst, shards[idx], inv[r][col])
		}
	}
	return nil
}

func invertMatrix(m [][]byte) ([][]byte, error) {
	n := len(m)
	aug := make([][]byte, n)
	for i := 0; i < n; i++ {
		row := make([]byte, 2*n)
		copy(row[:n], m[i])
		row[n+i] = 1
		aug[i] = row
	}

	for col := 0; col < n; col++ {
		pivot := -1
		for r := col; r < n; r++ {
			if aug[r][col] != 0 {
				pivot = r
				break
			}
		}
		if pivot < 0 {
			return nil, errors.New("fec: singular matrix")
		}
		if pivot != col {
			aug[col], aug[pivot] = aug[pivot], aug[col]
		}
		invPivot := gfInv(aug[col][col])
		for c := col; c < 2*n; c++ {
			aug[col][c] = gfMul(aug[col][c], invPivot)
		}
		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			factor := aug[r][col]
			if factor == 0 {
				continue
			}
			for c := col; c < 2*n; c++ {
				aug[r][c] ^= gfMul(factor, aug[col][c])
			}
		}
	}

	inv := make([][]byte, n)
	for i := 0; i < n; i++ {
		inv[i] = aug[i][n:]
	}
	return inv, nil
}
