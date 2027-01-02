package gf256

// Reduce applies the same GF(256) elimination to the coefficient
// columns and their appended data. Rectangular windows can be rank deficient.
func Reduce(rows [][]byte, columns int) int {
	rank := 0
	for col := 0; col < columns && rank < len(rows); col++ {
		pivot := rank
		for pivot < len(rows) && rows[pivot][col] == 0 {
			pivot++
		}
		if pivot == len(rows) {
			continue
		}
		rows[rank], rows[pivot] = rows[pivot], rows[rank]
		src := rows[rank][col:]
		if src[0] != 1 {
			scale := &gfMulTable[Inv(src[0])]
			for i, b := range src {
				src[i] = scale[b]
			}
		}
		for r, row := range rows {
			if r != rank && row[col] != 0 {
				AddMul(row[col:], src, row[col])
			}
		}
		rank++
	}
	return rank
}
