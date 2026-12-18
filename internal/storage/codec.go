package storage

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/Severino/wow-forever-arbitrage/internal/market"
)

// codecVersion is the first byte of every encoded snapshot.
const codecVersion = 1

// encodeListings packs listings into one compact, gzip-compressed blob.
// A busy house has several hundred thousand listings; storing them as one
// value instead of one row each keeps reads and writes fast even on slow
// file systems such as Docker Desktop bind mounts on Windows.
func encodeListings(listings []market.Listing) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte(codecVersion)
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	w := bufio.NewWriter(zw)
	tmp := make([]byte, binary.MaxVarintLen64)
	put := func(v int64) {
		n := binary.PutVarint(tmp, v)
		w.Write(tmp[:n])
	}
	put(int64(len(listings)))
	for _, l := range listings {
		put(l.AuctionID)
		put(int64(l.ItemID))
		put(int64(l.UnitPrice))
		put(int64(l.Quantity))
		put(int64(l.TimeLeft))
	}
	if err := w.Flush(); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// decodeListings reverses encodeListings.
func decodeListings(data []byte) ([]market.Listing, error) {
	if len(data) == 0 || data[0] != codecVersion {
		return nil, errors.New("decode listings: unknown format")
	}
	zr, err := gzip.NewReader(bytes.NewReader(data[1:]))
	if err != nil {
		return nil, fmt.Errorf("decode listings: %w", err)
	}
	r := bufio.NewReader(zr)
	var readErr error
	get := func() int64 {
		if readErr != nil {
			return 0
		}
		v, err := binary.ReadVarint(r)
		if err != nil {
			readErr = err
		}
		return v
	}
	n := get()
	if readErr != nil || n < 0 {
		return nil, fmt.Errorf("decode listings: bad header: %v", readErr)
	}
	listings := make([]market.Listing, 0, n)
	for i := int64(0); i < n; i++ {
		l := market.Listing{
			AuctionID: get(),
			ItemID:    int(get()),
			UnitPrice: market.Money(get()),
			Quantity:  int(get()),
			TimeLeft:  market.TimeLeft(get()),
		}
		if readErr != nil {
			if readErr == io.EOF {
				readErr = io.ErrUnexpectedEOF
			}
			return nil, fmt.Errorf("decode listings: %w", readErr)
		}
		listings = append(listings, l)
	}
	return listings, nil
}
