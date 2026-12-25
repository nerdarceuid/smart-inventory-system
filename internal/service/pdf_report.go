package service

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

const (
	pdfPageWidth  = 792 // Letter landscape width (11 in * 72 pt)
	pdfPageHeight = 612 // Letter landscape height (8.5 in * 72 pt)
	pdfMarginX    = 32
	pdfRowsPerPg  = 28
)

type pdfColumn struct {
	header   string
	x        int
	maxChars int
}

var ledgerPDFColumns = []pdfColumn{
	{header: "ID", x: 36, maxChars: 7},
	{header: "Timestamp (UTC)", x: 80, maxChars: 19},
	{header: "SKU", x: 185, maxChars: 14},
	{header: "Product", x: 268, maxChars: 18},
	{header: "Type", x: 374, maxChars: 10},
	{header: "Delta", x: 432, maxChars: 7},
	{header: "Bal", x: 476, maxChars: 7},
	{header: "Status", x: 518, maxChars: 10},
	{header: "Reason", x: 576, maxChars: 20},
	{header: "User", x: 682, maxChars: 15},
}

// renderLedgerPDF builds a standards-compliant PDF 1.4 tabular audit report using built-in PDF base-14 fonts.
func renderLedgerPDF(rows []store.ListStockMovementsRow, generatedAt time.Time, filterSummary string) ([]byte, error) {
	totalPages := 1
	if len(rows) > 0 {
		totalPages = (len(rows) + pdfRowsPerPg - 1) / pdfRowsPerPg
	}

	pageStreams := make([]string, 0, totalPages)
	for pageIdx := 0; pageIdx < totalPages; pageIdx++ {
		start := pageIdx * pdfRowsPerPg
		end := start + pdfRowsPerPg
		if end > len(rows) {
			end = len(rows)
		}
		var pageRows []store.ListStockMovementsRow
		if start < len(rows) {
			pageRows = rows[start:end]
		}
		stream := buildLedgerPDFPageStream(pageRows, len(rows), generatedAt, filterSummary, pageIdx+1, totalPages)
		pageStreams = append(pageStreams, stream)
	}

	return assemblePDFDocument(pageStreams), nil
}

func buildLedgerPDFPageStream(
	rows []store.ListStockMovementsRow,
	totalRows int,
	generatedAt time.Time,
	filterSummary string,
	pageNum int,
	totalPages int,
) string {
	var b strings.Builder

	// Top orange accent rule
	b.WriteString("0.98 0.45 0.09 rg\n")
	fmt.Fprintf(&b, "%d %d %d 4 re f\n", pdfMarginX, pdfPageHeight-30, pdfPageWidth-2*pdfMarginX)

	// Title and subtitle
	b.WriteString("0.06 0.09 0.16 rg\n")
	b.WriteString("BT /F2 14 Tf ")
	fmt.Fprintf(&b, "%d %d Td (%s) Tj ET\n", pdfMarginX, pdfPageHeight-50, escapePDFText("Smart Inventory — Stock Movement Audit Ledger"))

	b.WriteString("0.35 0.40 0.48 rg\n")
	b.WriteString("BT /F1 8.5 Tf ")
	metaLine := fmt.Sprintf("Generated: %s UTC   |   Rows: %d   |   Filters: %s",
		generatedAt.UTC().Format("2006-01-02 15:04:05"),
		totalRows,
		truncatePDFCell(filterSummary, 90),
	)
	fmt.Fprintf(&b, "%d %d Td (%s) Tj ET\n", pdfMarginX, pdfPageHeight-64, escapePDFText(metaLine))

	// Table header bar
	headerY := pdfPageHeight - 92
	b.WriteString("0.95 0.96 0.98 rg\n")
	fmt.Fprintf(&b, "%d %d %d 18 re f\n", pdfMarginX, headerY, pdfPageWidth-2*pdfMarginX)
	b.WriteString("0.82 0.85 0.89 RG 0.5 w\n")
	fmt.Fprintf(&b, "%d %d m %d %d l S\n", pdfMarginX, headerY, pdfPageWidth-pdfMarginX, headerY)

	b.WriteString("0.20 0.25 0.33 rg\n")
	for _, col := range ledgerPDFColumns {
		fmt.Fprintf(&b, "BT /F2 8 Tf %d %d Td (%s) Tj ET\n", col.x, headerY+6, escapePDFText(col.header))
	}

	// Table rows
	rowHeight := 16
	if len(rows) == 0 {
		b.WriteString("0.45 0.50 0.58 rg\n")
		fmt.Fprintf(&b, "BT /F1 9 Tf %d %d Td (%s) Tj ET\n", pdfMarginX+4, headerY-24, escapePDFText("No stock movements matched the selected filters."))
	}

	for idx, row := range rows {
		rowBottomY := headerY - (idx+1)*rowHeight
		textY := rowBottomY + 5

		if row.IsVoided {
			b.WriteString("1.00 0.94 0.95 rg\n")
			fmt.Fprintf(&b, "%d %d %d %d re f\n", pdfMarginX, rowBottomY, pdfPageWidth-2*pdfMarginX, rowHeight)
		} else if idx%2 == 1 {
			b.WriteString("0.98 0.98 0.99 rg\n")
			fmt.Fprintf(&b, "%d %d %d %d re f\n", pdfMarginX, rowBottomY, pdfPageWidth-2*pdfMarginX, rowHeight)
		}

		// Row divider
		b.WriteString("0.90 0.92 0.94 RG 0.3 w\n")
		fmt.Fprintf(&b, "%d %d m %d %d l S\n", pdfMarginX, rowBottomY, pdfPageWidth-pdfMarginX, rowBottomY)

		if row.IsVoided {
			b.WriteString("0.72 0.11 0.20 rg\n")
		} else {
			b.WriteString("0.10 0.14 0.22 rg\n")
		}

		statusText := "ACTIVE"
		if row.IsVoided {
			statusText = "VOIDED"
		} else if row.VoidedMovementID.Valid {
			statusText = fmt.Sprintf("REV #%d", row.VoidedMovementID.Int64)
		}

		deltaStr := strconv.FormatInt(int64(row.QuantityDelta), 10)
		if row.QuantityDelta > 0 {
			deltaStr = "+" + deltaStr
		}

		cells := []string{
			fmt.Sprintf("#%d", row.ID),
			row.CreatedAt.UTC().Format("2006-01-02 15:04:05"),
			row.ProductSku,
			row.ProductName,
			string(row.MovementType),
			deltaStr,
			strconv.FormatInt(int64(row.BalanceAfter), 10),
			statusText,
			row.Reason,
			row.CreatedByEmail,
		}

		for colIdx, col := range ledgerPDFColumns {
			font := "/F1"
			if colIdx == 0 || colIdx == 1 || colIdx == 2 || colIdx == 4 || colIdx == 5 || colIdx == 6 {
				font = "/F3"
			}
			val := truncatePDFCell(cells[colIdx], col.maxChars)
			fmt.Fprintf(&b, "BT %s 7.5 Tf %d %d Td (%s) Tj ET\n", font, col.x, textY, escapePDFText(val))
		}
	}

	// Footer
	b.WriteString("0.82 0.85 0.89 RG 0.5 w\n")
	fmt.Fprintf(&b, "%d 34 m %d 34 l S\n", pdfMarginX, pdfPageWidth-pdfMarginX)
	b.WriteString("0.45 0.50 0.58 rg\n")
	fmt.Fprintf(&b, "BT /F1 8 Tf %d 22 Td (%s) Tj ET\n", pdfMarginX, escapePDFText("Tamper-evident append-only stock movement ledger — Smart Inventory System"))
	pageLabel := fmt.Sprintf("Page %d of %d", pageNum, totalPages)
	fmt.Fprintf(&b, "BT /F1 8 Tf %d 22 Td (%s) Tj ET\n", pdfPageWidth-pdfMarginX-60, escapePDFText(pageLabel))

	return b.String()
}

func assemblePDFDocument(pageStreams []string) []byte {
	// Object IDs:
	// 1: Catalog
	// 2: Pages
	// 3: Font F1 (Helvetica)
	// 4: Font F2 (Helvetica-Bold)
	// 5: Font F3 (Courier)
	// For each page i (0-indexed):
	//   pageObjID    = 6 + i*2
	//   contentObjID = 7 + i*2
	totalObjs := 5 + len(pageStreams)*2
	offsets := make([]int, totalObjs+1)

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")

	writeObj := func(id int, body string) {
		offsets[id] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", id, body)
	}

	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")

	kidRefs := make([]string, 0, len(pageStreams))
	for i := range pageStreams {
		kidRefs = append(kidRefs, fmt.Sprintf("%d 0 R", 6+i*2))
	}
	writeObj(2, fmt.Sprintf("<< /Type /Pages /Kids [ %s ] /Count %d >>", strings.Join(kidRefs, " "), len(pageStreams)))
	writeObj(3, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	writeObj(4, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold >>")
	writeObj(5, "<< /Type /Font /Subtype /Type1 /BaseFont /Courier >>")

	for i, stream := range pageStreams {
		pageObjID := 6 + i*2
		contentObjID := 7 + i*2

		pageBody := fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Resources << /Font << /F1 3 0 R /F2 4 0 R /F3 5 0 R >> >> /Contents %d 0 R >>",
			pdfPageWidth, pdfPageHeight, contentObjID,
		)
		writeObj(pageObjID, pageBody)

		streamBody := fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(stream), stream)
		writeObj(contentObjID, streamBody)
	}

	xrefOffset := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", totalObjs+1)
	buf.WriteString("0000000000 65535 f \n")
	for id := 1; id <= totalObjs; id++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[id])
	}

	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", totalObjs+1, xrefOffset)
	return buf.Bytes()
}

func truncatePDFCell(raw string, maxChars int) string {
	clean := toPrintableASCII(raw)
	if len(clean) <= maxChars {
		return clean
	}
	if maxChars <= 3 {
		return clean[:maxChars]
	}
	return clean[:maxChars-3] + "..."
}

func toPrintableASCII(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r == '\u2014' || r == '\u2013':
			b.WriteByte('-')
		case r >= 32 && r <= 126:
			b.WriteRune(r)
		default:
			b.WriteByte('?')
		}
	}
	return strings.TrimSpace(b.String())
}

func escapePDFText(raw string) string {
	ascii := toPrintableASCII(raw)
	replacer := strings.NewReplacer(
		`\`, `\\`,
		`(`, `\(`,
		`)`, `\)`,
	)
	return replacer.Replace(ascii)
}
