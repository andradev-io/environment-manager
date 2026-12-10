package admin

import (
	"fmt"
)

// This file is a test-only QR code reader written from ISO/IEC 18004 (and
// the decoder layout ZXing uses), independent of the encoder in qr.go: it
// shares no placement, masking, table or Galois-field code with it. It reads
// symbols of versions 1-10 at error correction level M in byte mode, which
// is what the encoder produces, and it is strict: any module or codeword
// that a correct encoder would not have produced is an error, because a
// phone's reader may correct a few errors but our encoder must make none.

// qrReadResult is what readQR found in a symbol.
type qrReadResult struct {
	text    []byte
	version int
	mask    int
}

// readerGroup is one group of error correction blocks: count blocks of
// data data codewords each.
type readerGroup struct{ count, data int }

// readerECInfo is ISO/IEC 18004 Table 9 for level M: error correction
// codewords per block and the block groups.
type readerECInfo struct {
	ecPerBlock int
	groups     []readerGroup
}

var readerECTableM = map[int]readerECInfo{
	1:  {10, []readerGroup{{1, 16}}},
	2:  {16, []readerGroup{{1, 28}}},
	3:  {26, []readerGroup{{1, 44}}},
	4:  {18, []readerGroup{{2, 32}}},
	5:  {24, []readerGroup{{2, 43}}},
	6:  {16, []readerGroup{{4, 27}}},
	7:  {18, []readerGroup{{4, 31}}},
	8:  {22, []readerGroup{{2, 38}, {2, 39}}},
	9:  {22, []readerGroup{{3, 36}, {2, 37}}},
	10: {26, []readerGroup{{4, 43}, {1, 44}}},
}

// readerTotalCodewords is ISO/IEC 18004 Table 1, total codewords per version.
var readerTotalCodewords = map[int]int{
	1: 26, 2: 44, 3: 70, 4: 100, 5: 134, 6: 172, 7: 196, 8: 242, 9: 292, 10: 346,
}

// readerRemainderBits is ISO/IEC 18004 Table 1, remainder bits per version.
var readerRemainderBits = map[int]int{
	1: 0, 2: 7, 3: 7, 4: 7, 5: 7, 6: 7, 7: 0, 8: 0, 9: 0, 10: 0,
}

// readerByteCapacityM is ISO/IEC 18004 Table 7, byte mode capacity at level M.
var readerByteCapacityM = map[int]int{
	1: 14, 2: 26, 3: 42, 4: 62, 5: 84, 6: 106, 7: 122, 8: 152, 9: 180, 10: 213,
}

// readerAlignment is ISO/IEC 18004 Annex E, alignment pattern centre
// coordinates per version.
var readerAlignment = map[int][]int{
	1:  nil,
	2:  {6, 18},
	3:  {6, 22},
	4:  {6, 26},
	5:  {6, 30},
	6:  {6, 34},
	7:  {6, 22, 38},
	8:  {6, 24, 42},
	9:  {6, 26, 46},
	10: {6, 28, 50},
}

// readerFormatWordsM are the eight valid format information words for level
// M as they appear in the symbol (after the 0x5412 XOR), masks 0 to 7
// (ISO/IEC 18004 Annex C, Table C.1).
var readerFormatWordsM = [8]uint32{0x5412, 0x5125, 0x5E7C, 0x5B4B, 0x45F9, 0x40CE, 0x4F97, 0x4AA0}

// readerVersionWords are the version information words for versions 7 to 10
// (ISO/IEC 18004 Annex D, Table D.1).
var readerVersionWords = map[int]uint32{7: 0x07C94, 8: 0x085BC, 9: 0x09A99, 10: 0x0A4D3}

// readerGFMul multiplies in GF(2^8) with the QR field polynomial
// x^8+x^4+x^3+x^2+1 (0x11D) bit by bit, so the reader does not use the
// encoder's log and antilog tables.
func readerGFMul(a, b byte) byte {
	var p byte
	for b != 0 {
		if b&1 != 0 {
			p ^= a
		}
		carry := a&0x80 != 0
		a <<= 1
		if carry {
			a ^= 0x1D
		}
		b >>= 1
	}
	return p
}

// readerPolyRemainder returns v modulo the binary polynomial gen of degree
// deg, where v has width bits.
func readerPolyRemainder(v, gen uint32, deg, width int) uint32 {
	for bit := width - 1; bit >= deg; bit-- {
		if v&(1<<uint(bit)) != 0 {
			v ^= gen << uint(bit-deg)
		}
	}
	return v
}

func readerAbs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func readerChebyshev(dy, dx int) int {
	dy, dx = readerAbs(dy), readerAbs(dx)
	if dy > dx {
		return dy
	}
	return dx
}

// readerCheckFinder checks the finder pattern whose top-left module is at
// (top, left) and the light separator ring around it. Modules are m[row][col].
func readerCheckFinder(m [][]bool, top, left int) error {
	size := len(m)
	cy, cx := top+3, left+3
	for row := cy - 4; row <= cy+4; row++ {
		for col := cx - 4; col <= cx+4; col++ {
			if row < 0 || col < 0 || row >= size || col >= size {
				continue
			}
			d := readerChebyshev(row-cy, col-cx)
			want := d != 2 && d != 4 // dark centre 3x3, light ring, dark ring, light separator
			if m[row][col] != want {
				return fmt.Errorf("finder at (%d,%d): module (%d,%d) is %v, want %v", top, left, row, col, m[row][col], want)
			}
		}
	}
	return nil
}

// readerAlignmentCentres lists the alignment pattern centres that are drawn:
// every pair of Annex E coordinates except the three under the finders.
func readerAlignmentCentres(version int) [][2]int {
	coords := readerAlignment[version]
	if len(coords) == 0 {
		return nil
	}
	first, last := coords[0], coords[len(coords)-1]
	var out [][2]int
	for _, r := range coords {
		for _, c := range coords {
			if (r == first && c == first) || (r == first && c == last) || (r == last && c == first) {
				continue
			}
			out = append(out, [2]int{r, c})
		}
	}
	return out
}

// readerFunctionMap marks every module that is not a data module, the way
// ZXing's Version.buildFunctionPattern does: the three finder corners with
// their separators and format areas, the timing row and column, the
// alignment patterns and the version blocks.
func readerFunctionMap(size, version int) [][]bool {
	fn := make([][]bool, size)
	for i := range fn {
		fn[i] = make([]bool, size)
	}
	region := func(top, left, h, w int) {
		for row := top; row < top+h; row++ {
			for col := left; col < left+w; col++ {
				fn[row][col] = true
			}
		}
	}
	region(0, 0, 9, 9)
	region(0, size-8, 9, 8)
	region(size-8, 0, 8, 9)
	region(6, 0, 1, size)
	region(0, 6, size, 1)
	for _, c := range readerAlignmentCentres(version) {
		region(c[0]-2, c[1]-2, 5, 5)
	}
	if version >= 7 {
		region(0, size-11, 6, 3)
		region(size-11, 0, 3, 6)
	}
	return fn
}

// readerMasked reports whether the data mask with the given reference
// inverts the module at row i, column j. The forms are equivalent
// rewritings of the conditions in ISO/IEC 18004 Table 10.
func readerMasked(mask, i, j int) bool {
	switch mask {
	case 0:
		return (i+j)&1 == 0
	case 1:
		return i&1 == 0
	case 2:
		return j%3 == 0
	case 3:
		return (i+j)%3 == 0
	case 4:
		return (i/2+j/3)&1 == 0
	case 5:
		return (i*j)%6 == 0
	case 6:
		return (i*j)%6 < 3
	case 7:
		return (i+j+(i*j)%3)&1 == 0
	}
	panic("bad mask")
}

// readFormat reads both copies of the format information, MSB first, in
// the order ZXing's BitMatrixParser.readFormatInformation reads them.
func readFormat(m [][]bool) (uint32, uint32) {
	size := len(m)
	type rc struct{ row, col int }
	var first, second []rc
	for col := 0; col <= 5; col++ {
		first = append(first, rc{8, col})
	}
	first = append(first, rc{8, 7}, rc{8, 8}, rc{7, 8})
	for row := 5; row >= 0; row-- {
		first = append(first, rc{row, 8})
	}
	for row := size - 1; row >= size-7; row-- {
		second = append(second, rc{row, 8})
	}
	for col := size - 8; col < size; col++ {
		second = append(second, rc{8, col})
	}
	read := func(list []rc) uint32 {
		var v uint32
		for _, p := range list {
			v <<= 1
			if m[p.row][p.col] {
				v |= 1
			}
		}
		return v
	}
	return read(first), read(second)
}

// readVersionInfo reads both version information blocks, MSB first: the
// top-right block 3 wide and 6 tall, the bottom-left block 6 wide and 3 tall.
func readVersionInfo(m [][]bool) (uint32, uint32) {
	size := len(m)
	var tr, bl uint32
	for row := 5; row >= 0; row-- {
		for col := size - 9; col >= size-11; col-- {
			tr <<= 1
			if m[row][col] {
				tr |= 1
			}
		}
	}
	for col := 5; col >= 0; col-- {
		for row := size - 9; row >= size-11; row-- {
			bl <<= 1
			if m[row][col] {
				bl |= 1
			}
		}
	}
	return tr, bl
}

// readQR reads a symbol given as m[row][col] (true is dark), with no quiet
// zone, and returns the byte-mode text in it.
func readQR(m [][]bool) (qrReadResult, error) {
	var res qrReadResult
	size := len(m)
	for _, row := range m {
		if len(row) != size {
			return res, fmt.Errorf("matrix is not square")
		}
	}
	if size < 21 || (size-17)%4 != 0 {
		return res, fmt.Errorf("size %d is not a QR size", size)
	}
	version := (size - 17) / 4
	ec, ok := readerECTableM[version]
	if !ok {
		return res, fmt.Errorf("version %d not supported by the reader", version)
	}
	res.version = version

	// Function patterns.
	for _, f := range [][2]int{{0, 0}, {0, size - 7}, {size - 7, 0}} {
		if err := readerCheckFinder(m, f[0], f[1]); err != nil {
			return res, err
		}
	}
	for i := 8; i <= size-9; i++ {
		if m[6][i] != (i%2 == 0) {
			return res, fmt.Errorf("horizontal timing module (6,%d) wrong", i)
		}
		if m[i][6] != (i%2 == 0) {
			return res, fmt.Errorf("vertical timing module (%d,6) wrong", i)
		}
	}
	for _, c := range readerAlignmentCentres(version) {
		for row := c[0] - 2; row <= c[0]+2; row++ {
			for col := c[1] - 2; col <= c[1]+2; col++ {
				want := readerChebyshev(row-c[0], col-c[1]) != 1
				if m[row][col] != want {
					return res, fmt.Errorf("alignment pattern at (%d,%d): module (%d,%d) wrong", c[0], c[1], row, col)
				}
			}
		}
	}
	if !m[4*version+9][8] {
		return res, fmt.Errorf("dark module (%d,8) is light", 4*version+9)
	}

	// Format information: both copies, equal, a valid BCH(15,5) word for
	// level M.
	f1, f2 := readFormat(m)
	if f1 != f2 {
		return res, fmt.Errorf("format copies differ: %015b vs %015b", f1, f2)
	}
	if readerPolyRemainder(f1^0x5412, 0x537, 10, 15) != 0 {
		return res, fmt.Errorf("format word %015b fails the BCH check", f1)
	}
	data := (f1 ^ 0x5412) >> 10
	if data>>3 != 0 {
		return res, fmt.Errorf("format names EC level bits %02b, want 00 (M)", data>>3)
	}
	res.mask = int(data & 7)
	if readerFormatWordsM[res.mask] != f1 {
		return res, fmt.Errorf("format word %015b is not the Annex C word for M mask %d", f1, res.mask)
	}

	// Version information for version 7 and up.
	if version >= 7 {
		tr, bl := readVersionInfo(m)
		if tr != bl {
			return res, fmt.Errorf("version blocks differ: %018b vs %018b", tr, bl)
		}
		if readerPolyRemainder(tr, 0x1F25, 12, 18) != 0 {
			return res, fmt.Errorf("version word %018b fails the BCH check", tr)
		}
		if int(tr>>12) != version || readerVersionWords[version] != tr {
			return res, fmt.Errorf("version word %018b does not name version %d", tr, version)
		}
	}

	// Count the data modules: they must hold the version's codewords and
	// exactly its remainder bits.
	fn := readerFunctionMap(size, version)
	dataModules := 0
	for row := 0; row < size; row++ {
		for col := 0; col < size; col++ {
			if !fn[row][col] {
				dataModules++
			}
		}
	}
	total := 0
	for _, g := range ec.groups {
		total += g.count * (g.data + ec.ecPerBlock)
	}
	if total != readerTotalCodewords[version] {
		return res, fmt.Errorf("reader table: %d codewords, want %d", total, readerTotalCodewords[version])
	}
	if dataModules-total*8 != readerRemainderBits[version] {
		return res, fmt.Errorf("%d data modules for %d codewords, want %d remainder bits", dataModules, total, readerRemainderBits[version])
	}

	// Unmask and read the bits two columns at a time from the right, up
	// then down, skipping the vertical timing column.
	var bits []bool
	upward := true
	for right := size - 1; right > 0; right -= 2 {
		if right == 6 {
			right--
		}
		for n := 0; n < size; n++ {
			row := n
			if upward {
				row = size - 1 - n
			}
			for _, col := range []int{right, right - 1} {
				if fn[row][col] {
					continue
				}
				bits = append(bits, m[row][col] != readerMasked(res.mask, row, col))
			}
		}
		upward = !upward
	}
	if len(bits) != dataModules {
		return res, fmt.Errorf("read %d bits, want %d", len(bits), dataModules)
	}
	for i, b := range bits[total*8:] {
		if b {
			return res, fmt.Errorf("remainder bit %d is set", i)
		}
	}
	codewords := make([]byte, total)
	for i := range codewords {
		for k := 0; k < 8; k++ {
			codewords[i] <<= 1
			if bits[i*8+k] {
				codewords[i] |= 1
			}
		}
	}

	// De-interleave: data codewords column by column across the blocks
	// (the longer blocks come last and take the extra column), then the
	// error correction codewords the same way.
	type block struct{ data, ec []byte }
	var blocks []block
	for _, g := range ec.groups {
		for i := 0; i < g.count; i++ {
			blocks = append(blocks, block{data: make([]byte, 0, g.data)})
		}
	}
	dataLen := func(b int) int {
		n := 0
		for _, g := range ec.groups {
			if b < n+g.count {
				return g.data
			}
			n += g.count
		}
		panic("block index")
	}
	pos := 0
	maxData := ec.groups[len(ec.groups)-1].data
	for col := 0; col < maxData; col++ {
		for b := range blocks {
			if col < dataLen(b) {
				blocks[b].data = append(blocks[b].data, codewords[pos])
				pos++
			}
		}
	}
	for col := 0; col < ec.ecPerBlock; col++ {
		for b := range blocks {
			blocks[b].ec = append(blocks[b].ec, codewords[pos])
			pos++
		}
	}
	if pos != total {
		return res, fmt.Errorf("de-interleaving used %d of %d codewords", pos, total)
	}

	// Reed-Solomon: every syndrome S_k = r(alpha^k), k = 0..ec-1, of every
	// block must be zero, where r is the block's codewords as a polynomial
	// with the first codeword as the highest coefficient.
	var stream []byte
	for b, blk := range blocks {
		word := append(append([]byte{}, blk.data...), blk.ec...)
		alphaK := byte(1)
		for k := 0; k < ec.ecPerBlock; k++ {
			var s byte
			for _, c := range word {
				s = readerGFMul(s, alphaK) ^ c
			}
			if s != 0 {
				return res, fmt.Errorf("block %d: syndrome %d is %d, not 0", b, k, s)
			}
			alphaK = readerGFMul(alphaK, 2)
		}
		stream = append(stream, blk.data...)
	}

	// Parse the data bit stream: one byte-mode segment, terminator, then
	// zero bits to a byte boundary and the 0xEC 0x11 pad codewords.
	text, err := readerParseByteMode(stream, version)
	if err != nil {
		return res, err
	}
	res.text = text
	return res, nil
}

func readerParseByteMode(stream []byte, version int) ([]byte, error) {
	nbits := len(stream) * 8
	bit := func(i int) uint32 { return uint32(stream[i/8]>>(7-uint(i%8))) & 1 }
	p := 0
	take := func(n int) (uint32, error) {
		if p+n > nbits {
			return 0, fmt.Errorf("bit stream ends at %d, need %d more", p, n)
		}
		var v uint32
		for i := 0; i < n; i++ {
			v = v<<1 | bit(p)
			p++
		}
		return v, nil
	}
	mode, err := take(4)
	if err != nil {
		return nil, err
	}
	if mode != 0b0100 {
		return nil, fmt.Errorf("mode indicator %04b, want 0100 (byte)", mode)
	}
	countBits := 8
	if version >= 10 {
		countBits = 16
	}
	count, err := take(countBits)
	if err != nil {
		return nil, err
	}
	if int(count) > readerByteCapacityM[version] {
		return nil, fmt.Errorf("count %d over the version %d-M capacity", count, version)
	}
	text := make([]byte, count)
	for i := range text {
		v, err := take(8)
		if err != nil {
			return nil, err
		}
		text[i] = byte(v)
	}
	// Terminator: up to four zero bits, fewer only at the end of capacity.
	for i := 0; i < 4 && p < nbits; i++ {
		v, _ := take(1)
		if v != 0 {
			return nil, fmt.Errorf("terminator bit at %d is set", p-1)
		}
	}
	for p%8 != 0 {
		v, _ := take(1)
		if v != 0 {
			return nil, fmt.Errorf("byte-alignment bit at %d is set", p-1)
		}
	}
	pads := []byte{0xEC, 0x11}
	for i := 0; p < nbits; i++ {
		v, _ := take(8)
		if byte(v) != pads[i%2] {
			return nil, fmt.Errorf("pad codeword %d is %#02x, want %#02x", i, v, pads[i%2])
		}
	}
	return text, nil
}
