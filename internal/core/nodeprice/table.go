// table.go — the embedded prices (data/, written by scripts/price-data): a
// "name,on-demand,spot" row per machine type and region, USD per hour.
package nodeprice

import (
	"bufio"
	"compress/gzip"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"sync"
)

//go:embed data
var data embed.FS

// rates are a price without and with the spot discount; 0 when not known.
type rates [2]float64

func (r rates) of(spot bool) float64 {
	if spot {
		return r[1]
	}
	return r[0]
}

// region is one region's prices by name, in lower case: clouds differ in the
// case they write a machine type in.
type region map[string]rates

// source says where a cloud's prices come from and of what day they are.
type source struct {
	Date string `json:"date"`
	// GPUDate: of the GPUs attached to N1 machines, which come from another
	// table than the machines.
	GPUDate string `json:"gpuDate"`
}

var sources = sync.OnceValues(func() (map[Cloud]source, error) {
	raw, err := data.ReadFile("data/sources.json")
	if err != nil {
		return nil, err
	}
	var out map[Cloud]source
	return out, json.Unmarshal(raw, &out)
})

// readRegion reads a region's prices; nil when the table does not have it.
func readRegion(cloud Cloud, name string) (region, error) {
	file, err := data.Open("data/" + string(cloud) + "/" + name + ".csv.gz")
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	unpacked, err := gzip.NewReader(file)
	if err != nil {
		return nil, err
	}
	out := make(region)
	lines := bufio.NewScanner(unpacked)
	for lines.Scan() {
		fields := strings.Split(lines.Text(), ",")
		if len(fields) != 3 {
			return nil, fmt.Errorf("prices of %s %s: %q is not a row", cloud, name, lines.Text())
		}
		var price rates
		for i, field := range fields[1:] {
			if field == "" {
				continue
			}
			if price[i], err = strconv.ParseFloat(field, 64); err != nil {
				return nil, fmt.Errorf("prices of %s %s: %w", cloud, name, err)
			}
		}
		out[strings.ToLower(fields[0])] = price
	}
	return out, lines.Err()
}
