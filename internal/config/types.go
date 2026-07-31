// Package config loads the watch rules that drive matching and alerting.
package config

// Config is the parsed watch.yml.
type Config struct {
	Watch []Rule `yaml:"watch"`
}

// Rule is one watch entry. Every filter field is optional; an empty field means
// "don't constrain on this". That lets one rule cover a Display (which has
// neither Mem nor Disk) without special-casing.
type Rule struct {
	Name string `yaml:"name"`

	// Filters. Slice fields match if the product equals ANY element.
	Model    string   `yaml:"model"`    // refurbClearModel
	Screen   string   `yaml:"screen"`   // dimensionScreensize
	CPU      []string `yaml:"cpu"`      // chip parsed from the title, any-of
	Mem      []string `yaml:"mem"`      // tsMemorySize, any-of
	Disk     []string `yaml:"disk"`     // dimensionCapacity, any-of
	Keywords []string `yaml:"keywords"` // optional title substrings, ALL must appear

	// Price band. Expect is the price you consider fair.
	Expect float64 `yaml:"expect"`
	Under  float64 `yaml:"under"` // percent below Expect that counts as a deal
	Over   float64 `yaml:"over"`  // percent above Expect that is silenced entirely
}
