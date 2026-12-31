import Foundation
import Models
import WarpnetTransport

extension Voice {
  init(_ voice: WarpnetVoice) {
    self.init(id: voice.id,
              userId: voice.userId,
              audioKey: voice.audioKey,
              speaker: voice.speaker,
              title: voice.title,
              album: voice.album,
              durationMs: voice.durationMs,
              size: voice.size,
              isCopying: voice.isCopying,
              isWaiting: voice.isWaiting,
              isAdded: voice.isAdded,
              holders: voice.holders,
              sourceUserId: voice.sourceUserId,
              createdAt: voice.createdAt)
  }
}

public extension Voice {
  var createdDate: Date? {
    WarpnetFormat.date(fromRFC3339: createdAt)
  }
}

extension WarpnetVoice {
  init(_ voice: Voice) {
    self.init(id: voice.id,
              userId: voice.userId,
              audioKey: voice.audioKey,
              speaker: voice.speaker,
              title: voice.title,
              album: voice.album,
              durationMs: voice.durationMs,
              size: voice.size,
              sourceUserId: voice.sourceUserId,
              createdAt: voice.createdAt)
  }
}

extension [WarpnetVoice] {
  func attached(by authorId: String) -> [Voice] {
    filter { !$0.id.isEmpty && !$0.title.isEmpty && !$0.audioKey.isEmpty }
      .prefix(WarpnetLimits.maxAttachedVoices)
      .map { voice in
        var own = voice
        own.userId = authorId
        return Voice(own)
      }
  }
}

extension String {
  func withoutNames(of voices: [WarpnetVoice]) -> String {
    guard !voices.isEmpty else { return self }
    let names = voices.map { Voice($0).name }
    let lines = components(separatedBy: "\n")
    return lines.count <= names.count && zip(lines, names).allSatisfy(==) ? "" : self
  }
}
