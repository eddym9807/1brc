package main

import (
	"bufio"
	"bytes"
	"cmp"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	"slices"
	"sync"
	"time"
)

func main() {
	start := time.Now()
	defer func() {
		fmt.Println("Execution time:", time.Since(start))
	}()

	if len(os.Args) < 1 {
		log.Fatal("need measurements.txt filea as argument")
	}
	path := os.Args[1]
	f, err := os.Open(path)
	if err != nil {
		log.Fatal(err)
	}
	cities, err := Parallel(f)
	if err != nil {
		log.Fatal(err)
	}
	PrintResults(os.Stdout, cities)
}

func PrintResults(w io.Writer, cities Cities) {
	results := make([]Res, 0, len(cities))
	for c, s := range cities {
		results = append(results, NewRes(s, c))
	}

	slices.SortFunc(results, func(a, b Res) int {
		return cmp.Compare(a.CityName, b.CityName)
	})

	bw := bufio.NewWriter(w)
	defer bw.Flush()

	bw.WriteByte('{')
	for i, r := range results {
		bw.WriteString(r.String())
		if i < len(results)-1 {
			bw.WriteString(", ")
		}
	}
	bw.WriteByte('}')
}

const (
	bufferSize = 4 * 1024 * 1024
	sep        = '\n'
)

type Stats struct {
	Max, Min, Cant, Sum int
}

type Res struct {
	Min, Max, Avg float64
	CityName      string
}

func NewRes(s *Stats, city string) Res {
	return Res{
		Min:      float64(s.Min) / 10,
		Max:      float64(s.Max) / 10,
		Avg:      float64(s.Sum) / float64(s.Cant) / 10,
		CityName: city,
	}
}

func (r Res) String() string {
	return fmt.Sprintf("%s=%.1f/%.1f/%.1f", r.CityName, r.Min, r.Avg, r.Max)
}

type Cities map[string]*Stats

func (a Cities) Add(b Cities) {
	for city, stat := range b {
		saved, ok := a[city]
		if !ok {
			a[city] = stat
		} else {
			saved.Merge(stat)
		}
	}
}

func NewStat(n int) *Stats {
	return &Stats{
		Max:  n,
		Min:  n,
		Sum:  n,
		Cant: 1,
	}
}

func (s *Stats) Merge(b *Stats) {
	if b.Max > s.Max {
		s.Max = b.Max
	}
	if b.Min < s.Min {
		s.Min = b.Min
	}
	s.Sum += b.Sum
	s.Cant += b.Cant
}

func GetReaders(f *os.File, cant int) ([]io.Reader, error) {
	stats, err := f.Stat()
	if err != nil {
		return nil, err
	}
	totalBytes := stats.Size()

	readers := make([]io.Reader, 0, cant)
	chunkSize := totalBytes / int64(cant)

	const maxLineSize = 100
	buff := make([]byte, maxLineSize)

	currentStart := int64(0)

	for i := 0; i < cant-1; i++ {
		targetSplit := currentStart + chunkSize
		if targetSplit >= totalBytes {
			targetSplit = totalBytes - 1
		}

		n, err := f.ReadAt(buff, targetSplit)
		if err != nil && err != io.EOF {
			return nil, err
		}
		if n == 0 {
			break
		}

		offset := bytes.IndexByte(buff[:n], sep)
		if offset == -1 {
			return nil, fmt.Errorf("could not find newline within %d bytes of offset %d", maxLineSize, targetSplit)
		}

		newlinePos := targetSplit + int64(offset)
		chunkLen := (newlinePos + 1) - currentStart
		readers = append(readers, io.NewSectionReader(f, currentStart, chunkLen))
		currentStart = newlinePos + 1
	}

	remaining := totalBytes - currentStart
	if remaining > 0 {
		readers = append(readers, io.NewSectionReader(f, currentStart, remaining))
	}
	return readers, nil
}

func ParseInt(bs []byte) (int, []byte) {
	sepIdx := bytes.IndexByte(bs, ';')
	city := bs[:sepIdx]

	// Slice the number part
	numBs := bs[sepIdx+1:]
	n := len(numBs)

	// Custom parsing logic (inline for speed)
	// Last char is decimal, n-2 is dot.
	// We assume valid input format based on challenge rules.
	val := int(numBs[n-1] - '0') // Decimal part

	// Ones place
	val += int(numBs[n-3]-'0') * 10

	// Check for tens place or negative sign
	if n > 3 {
		c := numBs[n-4]
		if c == '-' {
			val = -val
		} else {
			// It is a digit (tens place)
			val += int(c-'0') * 100
			// Check for negative sign at the start of 3-digit number
			if n > 4 && numBs[n-5] == '-' {
				val = -val
			}
		}
	}
	return val, city
}

func Process(r io.Reader) Cities {
	buffer := make([]byte, bufferSize)
	cities := make(Cities, 1000) // Pre-allocating hints helps slightly
	var resto []byte

out:
	for {
		bytesPending := len(resto)
		if bytesPending > 0 {
			copy(buffer, resto)
		}

		n, err := r.Read(buffer[bytesPending:])
		chunck := buffer[:bytesPending+n]

		if len(chunck) > 0 {
			for {
				i := bytes.IndexByte(chunck, sep)
				if i == -1 {
					resto = slices.Clone(chunck)
					continue out
				}

				// OPTIMIZATION: Get just the int value, no struct allocation
				val, city := ParseInt(chunck[:i])

				// Compiler Optimization Note:
				// map[string(bytes)] lookup is optimized to NOT allocate a string
				// if it's just for the lookup.
				saved, ok := cities[string(city)]

				if ok {
					// Inline the Merge logic to avoid function call overhead
					if val > saved.Max {
						saved.Max = val
					}
					if val < saved.Min {
						saved.Min = val
					}
					saved.Sum += val
					saved.Cant++
				} else {
					// Only allocate memory when we see a NEW city
					cities[string(city)] = &Stats{
						Max:  val,
						Min:  val,
						Sum:  val,
						Cant: 1,
					}
				}

				chunck = chunck[i+1:]
			}
		}

		if err != nil {
			if err == io.EOF {
				break
			}
			log.Fatal(err)
		}
	}
	return cities
}

func Parallel(f *os.File) (Cities, error) {
	readers, err := GetReaders(f, runtime.NumCPU()-3)
	if err != nil {
		return nil, err
	}

	var wg sync.WaitGroup
	results := make([]Cities, len(readers))

	for i, r := range readers {
		wg.Go(func() {
			results[i] = Process(r)
		})
	}

	wg.Wait()

	// Merge results
	acc := results[0]
	for _, c := range results[1:] {
		acc.Add(c)
	}
	return acc, nil
}
