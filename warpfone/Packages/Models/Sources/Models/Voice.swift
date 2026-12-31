import Foundation

public struct Voice: Codable, Hashable, Identifiable, Sendable {
  public let id: String
  public let userId: String
  public let audioKey: String
  public let speaker: String
  public let title: String
  public let album: String
  public let durationMs: Int64
  public let size: Int64
  public let isCopying: Bool
  public let isWaiting: Bool
  public let isAdded: Bool
  public let holders: Int
  public let sourceUserId: String?
  public let createdAt: String?

  public var key: String {
    "\(userId)/\(id)"
  }

  public var name: String {
    speaker.isEmpty ? title : "\(speaker) — \(title)"
  }

  public init(id: String,
              userId: String,
              audioKey: String,
              speaker: String,
              title: String,
              album: String = "",
              durationMs: Int64,
              size: Int64,
              isCopying: Bool = false,
              isWaiting: Bool = false,
              isAdded: Bool = false,
              holders: Int = 0,
              sourceUserId: String? = nil,
              createdAt: String? = nil)
  {
    self.id = id
    self.userId = userId
    self.audioKey = audioKey
    self.speaker = speaker
    self.title = title
    self.album = album
    self.durationMs = durationMs
    self.size = size
    self.isCopying = isCopying
    self.isWaiting = isWaiting
    self.isAdded = isAdded
    self.holders = holders
    self.sourceUserId = sourceUserId
    self.createdAt = createdAt
  }

  public func isSameSpeaker(as other: Voice) -> Bool {
    speaker.lowercased() == other.speaker.lowercased()
  }

  public func isSameAlbum(as other: Voice) -> Bool {
    isSameSpeaker(as: other) && album.lowercased() == other.album.lowercased()
  }

  public func isSameUpdate(as other: Voice) -> Bool {
    userId == other.userId && createdAt == other.createdAt
  }

  public static func names(fromFile fileName: String) -> (speaker: String, title: String) {
    let bare = fileName.lowercased().hasSuffix(".mp3") ? String(fileName.dropLast(4)) : fileName
    let name = bare.replacingOccurrences(of: "_", with: " ")
      .split(whereSeparator: \.isWhitespace)
      .joined(separator: " ")
      .precomposedStringWithCanonicalMapping
    guard let dash = name.firstRange(of: #/ [-–—] /#) else { return ("", name) }
    let trimmed = { (part: Substring) in part.trimmingCharacters(in: .whitespaces) }
    return (trimmed(name[..<dash.lowerBound]), trimmed(name[dash.upperBound...]))
  }
}

public extension [Voice] {
  func adding(_ more: [Voice]) -> [Voice] {
    var known = Set(map(\.key))
    return self + more.filter { known.insert($0.key).inserted }
  }

  func grouped(by isSame: (Voice, Voice) -> Bool) -> [[Voice]] {
    var groups: [[Voice]] = []
    for voice in self {
      if let last = groups.last?.last, isSame(last, voice) {
        groups[groups.count - 1].append(voice)
      } else {
        groups.append([voice])
      }
    }
    return groups
  }

  func shifting(_ voice: Voice, by step: Int) -> [Voice]? {
    guard let from = firstIndex(where: { $0.key == voice.key }),
          indices.contains(from + step), self[from + step].isSameAlbum(as: voice)
    else { return nil }
    var moved = self
    moved.insert(moved.remove(at: from), at: from + step)
    return moved
  }
}
