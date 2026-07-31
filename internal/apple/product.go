// Package apple fetches and parses Apple's refurbished-store grid.
package apple

// Product is one refurbished item from the store grid.
//
// Refurb stock is one-of-a-kind: a PartNumber identifies a single physical
// machine, so it disappears from the grid once sold. That makes PartNumber the
// stable identity for dedup, price history, and delisting — never the URL,
// whose fnode query param Apple rotates on every fetch.
type Product struct {
	PartNumber string
	Title      string
	Model      string // refurbClearModel, e.g. "macbookpro" — stable, machine-readable
	CPU        string // derived from Title, e.g. "m4pro" — absent on Displays
	Screen     string // dimensionScreensize, e.g. "14inch"
	Mem        string // tsMemorySize, e.g. "32gb" — absent on ~1/3 of grid tiles
	Disk       string // dimensionCapacity, e.g. "1tb" — absent on Displays
	Price      float64
	Currency   string
	Ship       string // customerCommitString, e.g. "24 小時內"
	URL        string
}
