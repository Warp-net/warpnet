public struct WarpnetVoice: Codable, Equatable, Sendable {
  public var id: String
  public var userId: String
  public var audioKey: String
  public var speaker: String
  public var title: String
  public var album: String
  public var durationMs: Int64
  public var size: Int64
  public var isCopying: Bool
  public var isWaiting: Bool
  public var isAdded: Bool
  public var holders: Int
  public var sourceUserId: String?
  public var createdAt: String?

  enum CodingKeys: String, CodingKey {
    case id
    case userId = "user_id"
    case audioKey = "audio_key"
    case speaker
    case title
    case album
    case durationMs = "duration_ms"
    case size
    case isCopying = "is_copying"
    case isWaiting = "is_waiting"
    case isAdded = "is_added"
    case holders
    case sourceUserId = "source_user_id"
    case createdAt = "created_at"
  }

  public init(id: String,
              userId: String,
              audioKey: String,
              speaker: String = "",
              title: String,
              album: String = "",
              durationMs: Int64 = 0,
              size: Int64 = 0,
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

  public init(from decoder: Decoder) throws {
    let c = try decoder.container(keyedBy: CodingKeys.self)
    id = try c.value(.id, "")
    userId = try c.value(.userId, "")
    audioKey = try c.value(.audioKey, "")
    speaker = try c.value(.speaker, "")
    title = try c.value(.title, "")
    album = try c.value(.album, "")
    durationMs = try c.value(.durationMs, 0)
    size = try c.value(.size, 0)
    isCopying = try c.value(.isCopying, false)
    isWaiting = try c.value(.isWaiting, false)
    isAdded = try c.value(.isAdded, false)
    holders = try c.value(.holders, 0)
    sourceUserId = try c.decodeIfPresent(String.self, forKey: .sourceUserId)
    createdAt = try c.decodeIfPresent(String.self, forKey: .createdAt)
  }
}

public struct UploadVoiceEvent: Encodable, Equatable, Sendable {
  public var fileName: String
  public var data: String

  enum CodingKeys: String, CodingKey {
    case fileName = "file_name"
    case data
  }

  public init(fileName: String, data: String) {
    self.fileName = fileName
    self.data = data
  }
}

public struct CopyVoiceEvent: Encodable, Equatable, Sendable {
  public var voice: WarpnetVoice

  enum CodingKeys: String, CodingKey {
    case voice
  }

  public init(voice: WarpnetVoice) {
    self.voice = voice
  }
}

public struct AddedVoiceResponse: Decodable, Equatable, Sendable {
  public var voice: WarpnetVoice?
  public var isDuplicate: Bool

  enum CodingKeys: String, CodingKey {
    case voice
    case isDuplicate = "is_duplicate"
  }

  public init(from decoder: Decoder) throws {
    let c = try decoder.container(keyedBy: CodingKeys.self)
    voice = try c.decodeIfPresent(WarpnetVoice.self, forKey: .voice)
    isDuplicate = try c.value(.isDuplicate, false)
  }
}

public struct EditVoiceEvent: Encodable, Equatable, Sendable {
  public var voiceId: String
  public var speaker: String
  public var title: String
  public var album: String

  enum CodingKeys: String, CodingKey {
    case voiceId = "voice_id"
    case speaker
    case title
    case album
  }

  public init(voiceId: String, speaker: String, title: String, album: String) {
    self.voiceId = voiceId
    self.speaker = speaker
    self.title = title
    self.album = album
  }
}

public struct MoveVoiceEvent: Encodable, Equatable, Sendable {
  public var voiceId: String
  public var beforeId: String

  enum CodingKeys: String, CodingKey {
    case voiceId = "voice_id"
    case beforeId = "before_id"
  }

  public init(voiceId: String, beforeId: String) {
    self.voiceId = voiceId
    self.beforeId = beforeId
  }
}

public struct DeleteVoiceEvent: Encodable, Equatable, Sendable {
  public var voiceId: String

  enum CodingKeys: String, CodingKey {
    case voiceId = "voice_id"
  }

  public init(voiceId: String) {
    self.voiceId = voiceId
  }
}

public struct RenameAlbumEvent: Encodable, Equatable, Sendable {
  public var speaker: String
  public var album: String
  public var title: String

  enum CodingKeys: String, CodingKey {
    case speaker
    case album
    case title
  }

  public init(speaker: String, album: String, title: String) {
    self.speaker = speaker
    self.album = album
    self.title = title
  }
}

public struct DeleteAlbumEvent: Encodable, Equatable, Sendable {
  public var speaker: String
  public var album: String

  enum CodingKeys: String, CodingKey {
    case speaker
    case album
  }

  public init(speaker: String, album: String) {
    self.speaker = speaker
    self.album = album
  }
}

public struct SetVoiceStatusEvent: Encodable, Equatable, Sendable {
  public var voice: WarpnetVoice?

  enum CodingKeys: String, CodingKey {
    case voice
  }

  public init(voice: WarpnetVoice? = nil) {
    self.voice = voice
  }
}

public struct GetVoiceStatusEvent: Encodable, Equatable, Sendable {
  public var userId: String

  enum CodingKeys: String, CodingKey {
    case userId = "user_id"
  }

  public init(userId: String) {
    self.userId = userId
  }
}

public struct VoiceStatusResponse: Decodable, Equatable, Sendable {
  public var voice: WarpnetVoice?

  enum CodingKeys: String, CodingKey {
    case voice
  }

  public init(from decoder: Decoder) throws {
    let c = try decoder.container(keyedBy: CodingKeys.self)
    voice = try c.decodeIfPresent(WarpnetVoice.self, forKey: .voice)
  }
}

public struct GetVoiceEvent: Encodable, Equatable, Sendable {
  public var userId: String
  public var voiceId: String

  enum CodingKeys: String, CodingKey {
    case userId = "user_id"
    case voiceId = "voice_id"
  }

  public init(userId: String, voiceId: String) {
    self.userId = userId
    self.voiceId = voiceId
  }
}

public struct GetVoicesEvent: Encodable, Equatable, Sendable {
  public var userId: String
  public var limit: Int
  public var cursor: String

  enum CodingKeys: String, CodingKey {
    case userId = "user_id"
    case limit
    case cursor
  }

  public init(userId: String, limit: Int, cursor: String) {
    self.userId = userId
    self.limit = limit
    self.cursor = cursor
  }
}

public struct GetVoiceUpdatesEvent: Encodable, Equatable, Sendable {
  public var limit: Int
  public var cursor: String

  enum CodingKeys: String, CodingKey {
    case limit
    case cursor
  }

  public init(limit: Int, cursor: String) {
    self.limit = limit
    self.cursor = cursor
  }
}

public struct VoicesResponse: Decodable, Equatable, Sendable {
  public var voices: [WarpnetVoice]
  public var total: Int
  public var cursor: String
  public var isOffline: Bool
  public var isUnsupported: Bool

  enum CodingKeys: String, CodingKey {
    case voices
    case total
    case cursor
    case isOffline = "is_offline"
    case isUnsupported = "is_unsupported"
  }

  public init(from decoder: Decoder) throws {
    let c = try decoder.container(keyedBy: CodingKeys.self)
    voices = try c.value(.voices, [])
    total = try c.value(.total, 0)
    cursor = try c.value(.cursor, "")
    isOffline = try c.value(.isOffline, false)
    isUnsupported = try c.value(.isUnsupported, false)
  }
}

public struct GetVoiceSoundEvent: Encodable, Equatable, Sendable {
  public var userId: String
  public var audioKey: String
  public var offset: Int64

  enum CodingKeys: String, CodingKey {
    case userId = "user_id"
    case audioKey = "audio_key"
    case offset
  }

  public init(userId: String, audioKey: String, offset: Int64) {
    self.userId = userId
    self.audioKey = audioKey
    self.offset = offset
  }
}

public struct SearchVoicesEvent: Encodable, Equatable, Sendable {
  public var query: String
  public var isNetwork: Bool

  enum CodingKeys: String, CodingKey {
    case query
    case isNetwork = "is_network"
  }

  public init(query: String, isNetwork: Bool) {
    self.query = query
    self.isNetwork = isNetwork
  }
}

public struct SearchVoicesResponse: Decodable, Equatable, Sendable {
  public var near: [WarpnetVoice]
  public var network: [WarpnetVoice]
  public var isLimited: Bool

  enum CodingKeys: String, CodingKey {
    case near
    case network
    case isLimited = "is_limited"
  }

  public init(from decoder: Decoder) throws {
    let c = try decoder.container(keyedBy: CodingKeys.self)
    near = try c.value(.near, [])
    network = try c.value(.network, [])
    isLimited = try c.value(.isLimited, false)
  }
}
