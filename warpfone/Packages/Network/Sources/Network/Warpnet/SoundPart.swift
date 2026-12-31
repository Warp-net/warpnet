import WarpnetTransport

public struct SoundPart: Equatable, Sendable {
  public let offset: Int64
  public let size: Int

  init(offset: Int64, size: Int) {
    self.offset = offset
    self.size = size
  }

  public init(at position: Int64, of soundSize: Int64) {
    let first = WarpnetLimits.firstSoundPartBytes
    let next = WarpnetLimits.nextSoundPartBytes
    let isFirst = position < first
    offset = isFirst ? 0 : position - (position - first) % next
    size = Int(max(0, min(isFirst ? first : next, soundSize - offset)))
  }

  static func all(of soundSize: Int64) -> [SoundPart] {
    var parts: [SoundPart] = []
    var offset: Int64 = 0
    while offset < soundSize {
      let part = SoundPart(at: offset, of: soundSize)
      parts.append(part)
      offset += Int64(part.size)
    }
    return parts
  }
}
