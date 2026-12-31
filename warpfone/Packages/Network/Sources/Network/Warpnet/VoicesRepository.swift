import Foundation
import Models
import WarpnetTransport

public struct VoicesPage: Sendable {
  public var voices: [Voice] = []
  public var total = 0
  public var hasMore = false
  public var isOffline = false
  public var isUnsupported = false

  public init() {}
}

public struct FoundVoices: Sendable {
  public let near: [Voice]
  public let network: [Voice]
  public let isLimited: Bool
}

public actor VoicesRepository {
  public static let maxAttached = WarpnetLimits.maxAttachedVoices
  public static let maxBytes = WarpnetLimits.maxVoiceBytes

  private static let pageSize = 50
  private static let connectionWait = 40
  private static let retryDelay = Duration.seconds(2)
  private static let soundReplaced = "voices: the sound was replaced, start over"
  private static let voiceNotFound = "voice not found"

  private struct SavedVoices: Codable {
    let voices: [Voice]
    let total: Int
  }

  private let repository: WarpnetRepository
  private let store: VoiceStore
  private var loading: [String: Task<Data, Error>] = [:]

  init(repository: WarpnetRepository, store: VoiceStore = .shared) {
    self.repository = repository
    self.store = store
  }

  public func userName(_ userId: String) async throws -> String {
    try await repository.user(userId).username
  }

  public func voices(of userId: String, from offset: Int) async throws -> VoicesPage {
    try await page(ProtocolIds.PUBLIC_GET_VOICES, GetVoicesEvent(userId: userId, limit: Self.pageSize, cursor: String(offset)))
  }

  public func updates(from offset: Int) async throws -> VoicesPage {
    try await page(ProtocolIds.PRIVATE_GET_VOICE_UPDATES, GetVoiceUpdatesEvent(limit: Self.pageSize, cursor: String(offset)))
  }

  public func search(_ query: String, isNetwork: Bool) async throws -> FoundVoices {
    let found: SearchVoicesResponse = try await repository.call(ProtocolIds.PRIVATE_GET_VOICE_SEARCH,
                                                                SearchVoicesEvent(query: query, isNetwork: isNetwork))
    return FoundVoices(near: found.near.map(Voice.init), network: found.network.map(Voice.init), isLimited: found.isLimited)
  }

  public func status(of userId: String) async throws -> Voice? {
    let status: VoiceStatusResponse = try await repository.call(ProtocolIds.PUBLIC_GET_VOICE_STATUS,
                                                                GetVoiceStatusEvent(userId: userId))
    return status.voice.map(Voice.init)
  }

  public func setStatus(_ voice: Voice?) async throws {
    try await repository.send(ProtocolIds.PRIVATE_POST_VOICE_STATUS, SetVoiceStatusEvent(voice: voice.map(WarpnetVoice.init)))
  }

  public func isDeleted(_ voice: Voice) async -> Bool {
    do {
      try await repository.send(ProtocolIds.PUBLIC_GET_VOICE, GetVoiceEvent(userId: voice.userId, voiceId: voice.id))
      return false
    } catch {
      return error.isFromNode(Self.voiceNotFound)
    }
  }

  public func copy(_ voice: Voice) async throws -> Voice {
    try await added(ProtocolIds.PRIVATE_POST_VOICE_COPY, CopyVoiceEvent(voice: WarpnetVoice(voice))).voice
  }

  public func upload(_ sound: Data, named fileName: String) async throws -> (voice: Voice, isDuplicate: Bool) {
    guard sound.count <= WarpnetLimits.maxVoiceBytes else { throw VoiceError.tooLarge }
    return try await added(ProtocolIds.PRIVATE_POST_UPLOAD_VOICE, UploadVoiceEvent(fileName: fileName, data: sound.base64EncodedString()))
  }

  public func edit(_ voice: Voice, speaker: String, title: String, album: String) async throws -> Voice {
    let event = EditVoiceEvent(voiceId: voice.id, speaker: speaker, title: title, album: album)
    let edited: WarpnetVoice = try await repository.call(ProtocolIds.PRIVATE_POST_VOICE_EDIT, event)
    return Voice(edited)
  }

  public func move(_ voice: Voice, before next: Voice?) async throws {
    try await repository.send(ProtocolIds.PRIVATE_POST_VOICE_MOVE, MoveVoiceEvent(voiceId: voice.id, beforeId: next?.id ?? ""))
  }

  public func delete(_ voice: Voice) async throws {
    try await repository.send(ProtocolIds.PRIVATE_DELETE_VOICE, DeleteVoiceEvent(voiceId: voice.id))
  }

  public func renameAlbum(of voice: Voice, to title: String) async throws {
    try await repository.send(ProtocolIds.PRIVATE_POST_VOICE_ALBUM,
                              RenameAlbumEvent(speaker: voice.speaker, album: voice.album, title: title))
  }

  public func deleteAlbum(of voice: Voice) async throws {
    try await repository.send(ProtocolIds.PRIVATE_DELETE_VOICE_ALBUM, DeleteAlbumEvent(speaker: voice.speaker, album: voice.album))
  }

  public func sound(of voice: Voice, _ part: SoundPart) async throws -> Data {
    let name = "\(voice.audioKey)/\(part.offset)"
    if let task = loading[name] { return try await task.value }
    let task = Task { try await load(voice, part) }
    loading[name] = task
    defer { loading[name] = nil }
    return try await task.value
  }

  public func prepare(_ voice: Voice) async {
    for part in SoundPart.all(of: voice.size) {
      while await !store.has(voice.audioKey, part) {
        if (try? await sound(of: voice, part)) != nil {
          guard await store.has(voice.audioKey, part) else { return }
        } else {
          try? await Task.sleep(for: Self.retryDelay)
        }
        if Task.isCancelled { return }
      }
    }
  }

  public func savedVoices(_ list: String) async -> VoicesPage? {
    guard let saved: SavedVoices = await store.readList(list) else { return nil }
    var page = VoicesPage()
    page.voices = saved.voices
    page.total = saved.total
    return page
  }

  public func save(_ page: VoicesPage, as list: String) async {
    await store.writeList(list, SavedVoices(voices: page.voices, total: page.total))
  }

  static func sound(from raw: Data) -> Data? {
    guard let field = raw.range(of: Data(#""data":""#.utf8)),
          let end = raw[field.upperBound...].firstIndex(of: UInt8(ascii: "\""))
    else { return nil }
    return Data(base64Encoded: raw[field.upperBound ..< end])
  }

  private func added(_ route: String, _ event: some Encodable & Sendable) async throws -> (voice: Voice, isDuplicate: Bool) {
    let added: AddedVoiceResponse = try await repository.call(route, event)
    guard let voice = added.voice else { throw VoiceError.damaged }
    return (Voice(voice), added.isDuplicate)
  }

  private func page(_ route: String, _ event: some Encodable & Sendable) async throws -> VoicesPage {
    let answer: VoicesResponse = try await repository.call(route, event)
    var page = VoicesPage()
    page.voices = answer.voices.map(Voice.init)
    page.total = answer.total
    page.hasMore = !answer.cursor.isEmpty && answer.cursor != WarpnetRepository.endCursor
    page.isOffline = answer.isOffline
    page.isUnsupported = answer.isUnsupported
    return page
  }

  private func load(_ voice: Voice, _ part: SoundPart) async throws -> Data {
    if let saved = await store.read(voice.audioKey, part) { return saved }
    let client = repository.session.client
    for _ in 0 ..< Self.connectionWait where await client.state != .connected {
      try await Task.sleep(for: .milliseconds(250))
    }
    let event = GetVoiceSoundEvent(userId: voice.userId, audioKey: voice.audioKey, offset: part.offset)
    do {
      let raw = try await client.requestBytes(ProtocolIds.PUBLIC_GET_VOICE_AUDIO, body: WarpnetJSON.encode(event))
      guard let sound = Self.sound(from: raw), sound.count == part.size else { throw VoiceError.damaged }
      await store.write(voice.audioKey, part, sound)
      return sound
    } catch {
      if error.isFromNode(Self.soundReplaced) { await store.drop(voice.audioKey) }
      throw error
    }
  }
}
