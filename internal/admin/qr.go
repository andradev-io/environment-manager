package admin

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mattn/go-isatty"
	"github.com/muesli/termenv"
)

const (
	// qrQuietZone is the light border around the symbol, in modules
	// (ISO/IEC 18004 section 6.3.8 requires four).
	qrQuietZone = 4
	// qrDarkColour and qrLightColour are xterm 256-colour indexes for pure
	// black (#000000) and pure white (#ffffff). Terminal themes remap the 16
	// basic colours but not these, so the code is black on white on a dark
	// or a light theme alike.
	qrDarkColour  = 16
	qrLightColour = 231
	// qrScanHint follows the code on a terminal.
	qrScanHint = "If your app cannot scan it, enlarge the window or make the font smaller so the whole code and its white border fit, then try again."
)

// RenderTerminal writes a QR code for data to w as black-on-white Unicode
// half blocks with a quiet zone. If w is not a terminal, it prints the URI
// as text instead.
func RenderTerminal(w io.Writer, data string) error {
	f, ok := w.(*os.File)
	if !ok || (!isatty.IsTerminal(f.Fd()) && !isatty.IsCygwinTerminal(f.Fd())) {
		fmt.Fprintf(w, "Scan this URI with your authenticator app:\n%s\n", data)
		return nil
	}
	// A Windows console shows the colours only with virtual terminal
	// processing on; elsewhere this does nothing.
	restore, err := termenv.EnableVirtualTerminalProcessing(termenv.NewOutput(f, termenv.WithProfile(termenv.ANSI256)))
	if err != nil {
		fmt.Fprintf(w, "Could not show a QR code here (%v). Use this URI instead:\n%s\n", err, data)
		return nil
	}
	defer func() { _ = restore() }()
	renderQR(w, data)
	return nil
}

// renderQR writes the QR code for data and the scan hint, or the URI when
// data cannot be encoded.
func renderQR(w io.Writer, data string) {
	matrix, err := encodeQR(data)
	if err != nil {
		fmt.Fprintf(w, "Could not generate QR code (%v). Use this URI instead:\n%s\n", err, data)
		return
	}
	renderHalfBlock(w, matrix)
	fmt.Fprintln(w, qrScanHint)
}

// renderHalfBlock draws the matrix m (m[row][column], true for dark) with a
// qrQuietZone-module light border. Each character cell is an upper half
// block U+2580 showing two modules: the top one in the foreground colour
// and the bottom one in the background colour, both set explicitly, so the
// terminal's own colours never show. Every line ends with a colour reset.
func renderHalfBlock(w io.Writer, m [][]bool) {
	size := len(m)
	full := size + 2*qrQuietZone
	colour := func(row, col int) int {
		row, col = row-qrQuietZone, col-qrQuietZone
		if row >= 0 && row < size && col >= 0 && col < size && m[row][col] {
			return qrDarkColour
		}
		return qrLightColour
	}
	var b strings.Builder
	for row := 0; row < full; row += 2 {
		b.Reset()
		fg, bg := -1, -1
		for col := 0; col < full; col++ {
			if top := colour(row, col); top != fg {
				fmt.Fprintf(&b, "\x1b[38;5;%dm", top)
				fg = top
			}
			// The row under the last one is outside the border: light.
			if bottom := colour(row+1, col); bottom != bg {
				fmt.Fprintf(&b, "\x1b[48;5;%dm", bottom)
				bg = bottom
			}
			b.WriteString("▀")
		}
		b.WriteString("\x1b[0m\n")
		_, _ = io.WriteString(w, b.String())
	}
}

// EncodeQRMatrix returns the QR code module matrix for data, m[row][column],
// true for a dark module, without the quiet zone. The first-run setup sends
// it to the panel, which draws it.
func EncodeQRMatrix(data string) ([][]bool, error) {
	return encodeQR(data)
}

// encodeQR produces a minimal QR code matrix for the given data. This is a
// simplified encoder supporting version 1-10, error correction level M, byte
// mode only. It is sufficient for otpauth:// URIs which are short ASCII strings.
// The matrix is m[row][column], true for a dark module, without quiet zone.
func encodeQR(data string) ([][]bool, error) {
	return encodeQRWithMask(data, -1)
}

// encodeQRWithMask is encodeQR with a fixed data mask (0-7), or the mask with
// the lowest ISO/IEC 18004 penalty when mask is negative.
func encodeQRWithMask(data string, mask int) ([][]bool, error) {
	if mask > 7 {
		return nil, fmt.Errorf("mask %d out of range", mask)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("empty data")
	}
	// Find minimum version that fits the data at EC level M.
	version := findVersion(len(data))
	if version == 0 {
		return nil, fmt.Errorf("data too long for QR encoding")
	}
	size := version*4 + 17
	matrix := make([][]bool, size)
	for i := range matrix {
		matrix[i] = make([]bool, size)
	}
	reserved := make([][]bool, size)
	for i := range reserved {
		reserved[i] = make([]bool, size)
	}

	placeFinderPatterns(matrix, reserved, size)
	placeAlignmentPatterns(matrix, reserved, version, size)
	placeTimingPatterns(matrix, reserved, size)
	placeDarkModule(matrix, reserved, size)
	placeFormatInfo(reserved, size) // reserve format info areas
	placeVersionInfo(reserved, version, size)

	encoded := encodeData(data, version)
	placeData(matrix, reserved, encoded, size)
	if version >= 7 {
		writeVersionBits(matrix, size, version)
	}
	// Choose the mask once, then apply it and write the format information
	// that names that same mask.
	if mask < 0 {
		mask = bestMaskIndex(matrix, reserved, size)
	}
	applyMask(matrix, reserved, size, mask)
	writeFormatBits(matrix, size, mask)
	return matrix, nil
}

func findVersion(dataLen int) int {
	// Byte mode capacity at EC level M for versions 1-10.
	capacities := []int{0, 14, 26, 42, 62, 84, 106, 122, 152, 180, 213}
	for v := 1; v <= 10; v++ {
		if dataLen <= capacities[v] {
			return v
		}
	}
	return 0
}

func placeFinderPatterns(m, r [][]bool, size int) {
	positions := [][2]int{{0, 0}, {size - 7, 0}, {0, size - 7}}
	for _, pos := range positions {
		for dy := 0; dy < 7; dy++ {
			for dx := 0; dx < 7; dx++ {
				y, x := pos[0]+dy, pos[1]+dx
				dark := dy == 0 || dy == 6 || dx == 0 || dx == 6 ||
					(dy >= 2 && dy <= 4 && dx >= 2 && dx <= 4)
				m[y][x] = dark
				r[y][x] = true
			}
		}
		// Separator (white border around finder).
		for i := -1; i <= 7; i++ {
			setIfValid(m, r, pos[0]-1, pos[1]+i, false)
			setIfValid(m, r, pos[0]+7, pos[1]+i, false)
			setIfValid(m, r, pos[0]+i, pos[1]-1, false)
			setIfValid(m, r, pos[0]+i, pos[1]+7, false)
		}
	}
}

func setIfValid(m, r [][]bool, y, x int, v bool) {
	if y >= 0 && y < len(m) && x >= 0 && x < len(m) {
		m[y][x] = v
		r[y][x] = true
	}
}

func placeAlignmentPatterns(m, r [][]bool, version, size int) {
	if version < 2 {
		return
	}
	centers := alignmentCenters(version)
	for _, cy := range centers {
		for _, cx := range centers {
			if overlapsFinder(cy, cx, size) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					y, x := cy+dy, cx+dx
					dark := dy == -2 || dy == 2 || dx == -2 || dx == 2 || (dy == 0 && dx == 0)
					m[y][x] = dark
					r[y][x] = true
				}
			}
		}
	}
}

func alignmentCenters(version int) []int {
	if version == 1 {
		return nil
	}
	n := version/7 + 2
	step := (version*4 + 4) / (n - 1)
	if n == 2 {
		step = version*4 + 4
	}
	centers := make([]int, 0, n)
	last := version*4 + 10
	first := 6
	centers = append(centers, first)
	for i := 1; i < n-1; i++ {
		centers = append(centers, last-step*(n-1-i))
	}
	centers = append(centers, last)
	return centers
}

func overlapsFinder(y, x, size int) bool {
	if y <= 8 && x <= 8 {
		return true
	}
	if y <= 8 && x >= size-8 {
		return true
	}
	if y >= size-8 && x <= 8 {
		return true
	}
	return false
}

func placeTimingPatterns(m, r [][]bool, size int) {
	for i := 8; i < size-8; i++ {
		m[6][i] = i%2 == 0
		r[6][i] = true
		m[i][6] = i%2 == 0
		r[i][6] = true
	}
}

func placeDarkModule(m, r [][]bool, size int) {
	m[size-8][8] = true
	r[size-8][8] = true
}

func placeFormatInfo(r [][]bool, size int) {
	for i := 0; i < 9; i++ {
		if i < size {
			r[8][i] = true
			r[i][8] = true
		}
	}
	for i := 0; i < 8; i++ {
		r[8][size-1-i] = true
		r[size-1-i][8] = true
	}
}

func placeVersionInfo(r [][]bool, version, size int) {
	if version < 7 {
		return
	}
	for i := 0; i < 6; i++ {
		for j := 0; j < 3; j++ {
			r[i][size-11+j] = true
			r[size-11+j][i] = true
		}
	}
}

func encodeData(data string, version int) []bool {
	// Total codewords, EC codewords (all blocks) and block count for EC level
	// M, versions 1-10 (ISO/IEC 18004 Table 9). Every block has the same
	// number of EC codewords; when the data does not split evenly, the last
	// blocks take one data codeword more (version 8: 2x38 + 2x39, version 9:
	// 3x36 + 2x37, version 10: 4x43 + 1x44).
	type ecInfo struct {
		totalCodewords, ecCodewords, blocks int
	}
	table := map[int]ecInfo{
		1: {26, 10, 1}, 2: {44, 16, 1}, 3: {70, 26, 1}, 4: {100, 36, 2},
		5: {134, 48, 2}, 6: {172, 64, 4}, 7: {196, 72, 4}, 8: {242, 88, 4},
		9: {292, 110, 5}, 10: {346, 130, 5},
	}
	info := table[version]
	dataCapBytes := info.totalCodewords - info.ecCodewords

	bits := make([]bool, 0, dataCapBytes*8)
	// Mode indicator: byte mode = 0100.
	appendBits(&bits, 0b0100, 4)
	// Character count indicator.
	countBits := 8
	if version >= 10 {
		countBits = 16
	}
	appendBits(&bits, uint64(len(data)), countBits)
	// Data.
	for _, c := range []byte(data) {
		appendBits(&bits, uint64(c), 8)
	}
	// Terminator (up to 4 zero bits).
	totalBits := dataCapBytes * 8
	termLen := totalBits - len(bits)
	if termLen > 4 {
		termLen = 4
	}
	if termLen > 0 {
		appendBits(&bits, 0, termLen)
	}
	// Pad to byte boundary.
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	// Fill remaining bytes with pad codewords.
	pads := []byte{0xEC, 0x11}
	pi := 0
	for len(bits) < totalBits {
		appendBits(&bits, uint64(pads[pi%2]), 8)
		pi++
	}

	// Convert to bytes.
	dataBytes := bitsToBytes(bits)

	// Reed-Solomon error correction.
	dataBlocks, ecBlocks := interleave(dataBytes, info)
	result := make([]bool, 0, (info.totalCodewords)*8)
	for _, b := range dataBlocks {
		appendBits(&result, uint64(b), 8)
	}
	for _, b := range ecBlocks {
		appendBits(&result, uint64(b), 8)
	}
	return result
}

func appendBits(dst *[]bool, val uint64, n int) {
	for i := n - 1; i >= 0; i-- {
		*dst = append(*dst, (val>>uint(i))&1 == 1)
	}
}

func bitsToBytes(bits []bool) []byte {
	b := make([]byte, len(bits)/8)
	for i := range b {
		for j := 0; j < 8; j++ {
			if bits[i*8+j] {
				b[i] |= 1 << uint(7-j)
			}
		}
	}
	return b
}

func interleave(data []byte, info struct{ totalCodewords, ecCodewords, blocks int }) ([]byte, []byte) {
	dataPerBlock := (info.totalCodewords - info.ecCodewords) / info.blocks
	extra := (info.totalCodewords - info.ecCodewords) % info.blocks
	ecPerBlock := info.ecCodewords / info.blocks

	blocks := make([][]byte, info.blocks)
	for i := range blocks {
		sz := dataPerBlock
		if i >= info.blocks-extra {
			sz++
		}
		blocks[i] = data[:sz]
		data = data[sz:]
	}

	var interleaved []byte
	maxData := dataPerBlock
	if extra > 0 {
		maxData++
	}
	for i := 0; i < maxData; i++ {
		for _, b := range blocks {
			if i < len(b) {
				interleaved = append(interleaved, b[i])
			}
		}
	}

	ecAll := make([][]byte, info.blocks)
	for i, b := range blocks {
		ecAll[i] = rsEncode(b, ecPerBlock)
	}
	var ecInterleaved []byte
	for i := 0; i < ecPerBlock; i++ {
		for _, ec := range ecAll {
			ecInterleaved = append(ecInterleaved, ec[i])
		}
	}
	return interleaved, ecInterleaved
}

func placeData(m, r [][]bool, data []bool, size int) {
	bitIdx := 0
	upward := true
	for col := size - 1; col >= 0; col -= 2 {
		if col == 6 {
			col = 5
		}
		rows := make([]int, size)
		if upward {
			for i := 0; i < size; i++ {
				rows[i] = size - 1 - i
			}
		} else {
			for i := 0; i < size; i++ {
				rows[i] = i
			}
		}
		for _, row := range rows {
			for dx := 0; dx >= -1; dx-- {
				x := col + dx
				if x < 0 || r[row][x] {
					continue
				}
				if bitIdx < len(data) {
					m[row][x] = data[bitIdx]
					bitIdx++
				}
			}
		}
		upward = !upward
	}
}

// bestMaskIndex returns the mask with the lowest penalty for the unmasked
// matrix m. Each candidate is scored as the finished symbol would be, with
// its own format information (and the version information, already in m)
// in place, as ISO/IEC 18004 section 7.8.3 requires.
func bestMaskIndex(m, r [][]bool, size int) int {
	bestScore := -1
	bestIdx := 0
	for maskIdx := 0; maskIdx < 8; maskIdx++ {
		test := copyMatrix(m, size)
		applyMask(test, r, size, maskIdx)
		writeFormatBits(test, size, maskIdx)
		score := penaltyScore(test, size)
		if bestScore < 0 || score < bestScore {
			bestScore = score
			bestIdx = maskIdx
		}
	}
	return bestIdx
}

func copyMatrix(m [][]bool, size int) [][]bool {
	c := make([][]bool, size)
	for i := range c {
		c[i] = make([]bool, size)
		copy(c[i], m[i])
	}
	return c
}

func applyMask(m, r [][]bool, size, mask int) {
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if r[y][x] {
				continue
			}
			flip := false
			switch mask {
			case 0:
				flip = (y+x)%2 == 0
			case 1:
				flip = y%2 == 0
			case 2:
				flip = x%3 == 0
			case 3:
				flip = (y+x)%3 == 0
			case 4:
				flip = (y/2+x/3)%2 == 0
			case 5:
				flip = (y*x)%2+(y*x)%3 == 0
			case 6:
				flip = ((y*x)%2+(y*x)%3)%2 == 0
			case 7:
				flip = ((y+x)%2+(y*x)%3)%2 == 0
			}
			if flip {
				m[y][x] = !m[y][x]
			}
		}
	}
}

// writeFormatBits writes both copies of the 15-bit format information (EC
// level M, the given mask) at the positions of ISO/IEC 18004 section 7.9.1
// (Figure 25), bit 14 being the most significant. m is m[row][column].
//
// First copy, around the top-left finder: bits 0-5 down column 8 in rows
// 0-5, bits 6 and 7 in rows 7 and 8 (row 6 is the timing pattern), bit 8 at
// row 8 column 7, bits 9-14 along row 8 in columns 5 to 0 (column 6 is the
// timing pattern), so bit 14 sits at row 8 column 0.
//
// Second copy: bits 0-7 along row 8 from the right edge (columns size-1 to
// size-8) and bits 8-14 down column 8 in rows size-7 to size-1, below the
// dark module at row size-8, which stays dark.
func writeFormatBits(m [][]bool, size, mask int) {
	formatBits := formatInfo(0b00, mask)
	bit := func(i int) bool { return (formatBits>>uint(i))&1 == 1 }
	for i := 0; i <= 5; i++ {
		m[i][8] = bit(i)
	}
	m[7][8] = bit(6)
	m[8][8] = bit(7)
	m[8][7] = bit(8)
	for i := 9; i < 15; i++ {
		m[8][14-i] = bit(i)
	}
	for i := 0; i < 8; i++ {
		m[8][size-1-i] = bit(i)
	}
	for i := 8; i < 15; i++ {
		m[size-15+i][8] = bit(i)
	}
	m[size-8][8] = true
}

func writeVersionBits(m [][]bool, size, version int) {
	vinfo := versionInfo(version)
	for i := 0; i < 18; i++ {
		bit := (vinfo>>uint(i))&1 == 1
		y, x := i/3, i%3
		m[y][size-11+x] = bit
		m[size-11+x][y] = bit
	}
}

// penaltyScore evaluates a finished symbol with the four rules of ISO/IEC
// 18004 section 7.8.3.1 (Table 11). The mask choice only affects how easy
// the symbol is to read, never whether it decodes.
func penaltyScore(m [][]bool, size int) int {
	score := 0
	line := make([]bool, size)
	for i := 0; i < size; i++ {
		for j := 0; j < size; j++ {
			line[j] = m[i][j]
		}
		score += linePenalty(line)
		for j := 0; j < size; j++ {
			line[j] = m[j][i]
		}
		score += linePenalty(line)
	}
	// Rule 2: each 2x2 block of one colour scores 3.
	for y := 0; y+1 < size; y++ {
		for x := 0; x+1 < size; x++ {
			c := m[y][x]
			if m[y][x+1] == c && m[y+1][x] == c && m[y+1][x+1] == c {
				score += 3
			}
		}
	}
	// Rule 4: 10 points for each full 5% the dark proportion is away from 50%.
	dark := 0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if m[y][x] {
				dark++
			}
		}
	}
	total := size * size
	dev := dark*20 - total*10
	if dev < 0 {
		dev = -dev
	}
	score += dev / total * 10
	return score
}

// linePenalty scores one row or column with rules 1 and 3: a run of five or
// more modules of one colour scores 3 plus 1 per module over five, and each
// dark-light-dark-dark-dark-light-dark (1:1:3:1:1) pattern with four light
// modules before or after it scores 40. Modules outside the symbol count as
// light, as the quiet zone is.
func linePenalty(line []bool) int {
	score := 0
	run := 1
	for i := 1; i <= len(line); i++ {
		if i < len(line) && line[i] == line[i-1] {
			run++
			continue
		}
		if run >= 5 {
			score += 3 + run - 5
		}
		run = 1
	}
	at := func(i int) bool { return i >= 0 && i < len(line) && line[i] }
	finder := []bool{true, false, true, true, true, false, true}
	for i := 0; i+len(finder) <= len(line); i++ {
		match := true
		for k, want := range finder {
			if line[i+k] != want {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		lightBefore, lightAfter := true, true
		for k := 1; k <= 4; k++ {
			if at(i - k) {
				lightBefore = false
			}
			if at(i + len(finder) - 1 + k) {
				lightAfter = false
			}
		}
		if lightBefore || lightAfter {
			score += 40
		}
	}
	return score
}

// Reed-Solomon encoding over GF(256) with primitive polynomial 0x11D.
func rsEncode(data []byte, ecLen int) []byte {
	gen := rsGenerator(ecLen)
	result := make([]byte, ecLen)
	for _, d := range data {
		factor := d ^ result[0]
		copy(result, result[1:])
		result[ecLen-1] = 0
		for i := range result {
			result[i] ^= gfMul(factor, gen[i])
		}
	}
	return result
}

func rsGenerator(n int) []byte {
	g := []byte{1}
	for i := 0; i < n; i++ {
		g = gfPolyMul(g, []byte{1, gfPow(2, i)})
	}
	return g[1:] // skip leading 1
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	logA := gfLog[a]
	logB := gfLog[b]
	return gfExp[(int(logA)+int(logB))%255]
}

func gfPow(base byte, exp int) byte {
	if base == 0 {
		return 0
	}
	l := int(gfLog[base])
	return gfExp[(l*exp)%255]
}

func gfPolyMul(a, b []byte) []byte {
	result := make([]byte, len(a)+len(b)-1)
	for i, av := range a {
		for j, bv := range b {
			result[i+j] ^= gfMul(av, bv)
		}
	}
	return result
}

var gfExp [512]byte
var gfLog [256]byte

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x >= 256 {
			x ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

// formatInfo returns the 15-bit BCH-encoded format information for EC level and mask.
func formatInfo(ecLevel, mask int) uint32 {
	data := uint32(ecLevel<<3 | mask)
	bch := data << 10
	for i := 4; i >= 0; i-- {
		if bch&(1<<uint(i+10)) != 0 {
			bch ^= 0x537 << uint(i)
		}
	}
	return (data<<10 | bch) ^ 0x5412
}

// versionInfo returns the 18-bit BCH-encoded version information.
func versionInfo(version int) uint32 {
	data := uint32(version)
	bch := data << 12
	for i := 5; i >= 0; i-- {
		if bch&(1<<uint(i+12)) != 0 {
			bch ^= 0x1F25 << uint(i)
		}
	}
	return data<<12 | bch
}
