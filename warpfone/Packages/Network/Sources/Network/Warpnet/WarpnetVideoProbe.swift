import Foundation

/// Reads a video's length from its MP4/QuickTime boxes the way the node does:
/// the longest of the movie header and the tracks' media headers.
enum WarpnetVideoProbe {
  private struct Box {
    let type: String
    let payload: Range<Int>
  }

  /// nil when the boxes can't be read; the node then decides on its own.
  static func duration(of data: Data) -> TimeInterval? {
    data.withUnsafeBytes { bytes -> TimeInterval? in
      guard let top = boxes(bytes, in: 0 ..< bytes.count),
            let moov = top.first(where: { $0.type == "moov" }),
            let movie = boxes(bytes, in: moov.payload)
      else { return nil }
      var longest: TimeInterval = 0
      if let mvhd = movie.first(where: { $0.type == "mvhd" }) {
        guard let seconds = mediaDuration(bytes, mvhd.payload) else { return nil }
        longest = max(longest, seconds)
      }
      for trak in movie where trak.type == "trak" {
        guard let track = boxes(bytes, in: trak.payload) else { return nil }
        guard let mdia = track.first(where: { $0.type == "mdia" }) else { continue }
        guard let media = boxes(bytes, in: mdia.payload) else { return nil }
        guard let mdhd = media.first(where: { $0.type == "mdhd" }) else { continue }
        guard let seconds = mediaDuration(bytes, mdhd.payload) else { return nil }
        longest = max(longest, seconds)
      }
      return longest
    }
  }

  private static func boxes(_ bytes: UnsafeRawBufferPointer, in range: Range<Int>) -> [Box]? {
    var result: [Box] = []
    var offset = range.lowerBound
    while offset + 8 <= range.upperBound {
      var size = Int(u32(bytes, offset))
      var header = 8
      if size == 1 {
        guard offset + 16 <= range.upperBound else { return nil }
        let large = u64(bytes, offset + 8)
        guard large <= UInt64(range.upperBound - offset) else { return nil }
        size = Int(large)
        header = 16
      } else if size == 0 {
        size = range.upperBound - offset
      }
      guard size >= header, offset + size <= range.upperBound else { return nil }
      let type = String(decoding: bytes[offset + 4 ..< offset + 8], as: UTF8.self)
      result.append(Box(type: type, payload: offset + header ..< offset + size))
      offset += size
    }
    return result
  }

  private static func mediaDuration(_ bytes: UnsafeRawBufferPointer, _ payload: Range<Int>) -> TimeInterval? {
    guard let version = payload.isEmpty ? nil : bytes[payload.lowerBound] else { return nil }
    let start = payload.lowerBound + 4
    let timescale: UInt32
    let duration: UInt64
    if version == 1 {
      guard start + 28 <= payload.upperBound else { return nil }
      timescale = u32(bytes, start + 16)
      duration = u64(bytes, start + 20)
    } else {
      guard start + 16 <= payload.upperBound else { return nil }
      timescale = u32(bytes, start + 8)
      duration = UInt64(u32(bytes, start + 12))
    }
    guard timescale != 0, duration != .max, duration != UInt64(UInt32.max) else { return 0 }
    return Double(duration) / Double(timescale)
  }

  private static func u32(_ bytes: UnsafeRawBufferPointer, _ offset: Int) -> UInt32 {
    (0 ..< 4).reduce(UInt32(0)) { $0 << 8 | UInt32(bytes[offset + $1]) }
  }

  private static func u64(_ bytes: UnsafeRawBufferPointer, _ offset: Int) -> UInt64 {
    (0 ..< 8).reduce(UInt64(0)) { $0 << 8 | UInt64(bytes[offset + $1]) }
  }
}
