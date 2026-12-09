# jurisdiction

A Go library that embeds simplified country borders (Natural Earth 1:50m) so a
point can be resolved to an ISO 3166-1 alpha-2 country code offline. Only the
gzip-compressed data is embedded and unpacked on demand. No CGO and no runtime
downloads.

## Install

```sh
go get github.com/Warp-net/jurisdiction
```

## Usage

```go
import "github.com/Warp-net/jurisdiction"

data, err := jurisdiction.GetBorders()
if err != nil {
    return err
}
```

Each `GetBorders()` call returns a fresh `[]byte`.

## Format

Coordinates are degrees multiplied by 1000 and rounded. The data is a sequence of
countries, each one:

- 2 bytes: the country code;
- 4 zigzag varints: the bounding box `minLon, minLat, maxLon, maxLat`;
- 1 uvarint: the body length in bytes;
- the body: a uvarint ring count, then per ring a uvarint point count followed by
  zigzag varint deltas `lon, lat` from the previous point of the ring (the first
  point is a delta from `0, 0`).

Rings of one country are tested together with the even-odd rule, so holes need
no separate marking.

## License

The code is under the GNU Affero General Public License v3.0 (see `LICENSE`).
The border data comes from Natural Earth, which is in the public domain; see
`sources/README.md` for the exact source and how to rebuild it.
