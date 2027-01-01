import Models
@testable import Network
import WarpnetTransport
import XCTest

final class VoicesTests: XCTestCase {
  private let folder = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)

  override func tearDown() {
    try? FileManager.default.removeItem(at: folder)
  }

  private func wire(_ id: String, userId: String = "anna", title: String = "note") -> WarpnetVoice {
    WarpnetVoice(id: id, userId: userId, audioKey: String(repeating: "a", count: 64), title: title)
  }

  private func voice(_ id: String, speaker: String = "", album: String = "", size: Int64 = 0) -> Voice {
    Voice(id: id, userId: "anna", audioKey: String(repeating: "a", count: 64), speaker: speaker, title: id, album: album,
          durationMs: 0, size: size)
  }

  private let part = SoundPart(offset: 0, size: 300)

  private func makeVoices(_ binding: ScriptedBinding) async -> VoicesRepository {
    let router = await WarpnetRouter(session: ScriptedNode.pairedSession(binding))
    return VoicesRepository(repository: router.repository, store: VoiceStore(root: folder) { 1 << 30 })
  }

  func testAttachedVoicesBelongToTheAuthorAndBrokenOnesAreDropped() {
    XCTAssertEqual([wire("a", userId: "somebody")].attached(by: "boris").map(\.userId), ["boris"])
    XCTAssertTrue([wire(""), wire("b", title: "")].attached(by: "anna").isEmpty)
    XCTAssertEqual(Array(repeating: wire("a"), count: 20).attached(by: "anna").count, WarpnetLimits.maxAttachedVoices)
  }

  func testTextMadeOnlyOfVoiceNamesIsHidden() {
    let voices = [wire("a", title: "one"), wire("b", title: "two")]
    XCTAssertEqual("one\ntwo".withoutNames(of: voices), "")
    XCTAssertEqual("hello\ntwo".withoutNames(of: voices), "hello\ntwo")
    XCTAssertEqual("one".withoutNames(of: []), "one")
  }

  func testPostShowsItsVoicesInsteadOfTheirNames() throws {
    let tweet = WarpnetTweet(id: "T", text: "note", userId: "anna", username: "Anna", voices: [wire("a", userId: "x")])
    let shown = try decoded(WarpnetMapper.status(tweet, author: nil, viewer: .init()))
    XCTAssertEqual(shown.content.asRawText, "")
    XCTAssertEqual(shown.voices?.map(\.key), ["anna/a"])

    var hidden = tweet
    hidden.moderation = WarpnetModeration(isOk: false)
    XCTAssertEqual(try decoded(WarpnetMapper.status(hidden, author: nil, viewer: .init())).voices, [])
  }

  private func decoded(_ status: MastodonStatus) throws -> Status {
    let decoder = JSONDecoder()
    decoder.keyDecodingStrategy = .convertFromSnakeCase
    return try decoder.decode(Status.self, from: MastodonJSON.encode(status))
  }

  func testPageThatOverlapsThePreviousOneAddsOnlyNewVoices() {
    XCTAssertEqual([voice("a"), voice("b")].adding([voice("b"), voice("c"), voice("c")]).map(\.id), ["a", "b", "c"])
  }

  func testVoicesAreGroupedByTheSpeakerAndTheAlbum() {
    let voices = [voice("a", speaker: "Anna", album: "Road"), voice("b", speaker: "anna", album: "road"),
                  voice("c", speaker: "Anna"), voice("d", speaker: "Boris")]
    XCTAssertEqual(voices.grouped { $0.isSameSpeaker(as: $1) }.map { $0.map(\.id) }, [["a", "b", "c"], ["d"]])
    XCTAssertEqual(voices.grouped { $0.isSameAlbum(as: $1) }.map { $0.map(\.id) }, [["a", "b"], ["c"], ["d"]])
  }

  func testVoiceMovesOnlyInsideItsAlbum() {
    let voices = [voice("a", speaker: "Anna"), voice("b", speaker: "Anna"), voice("c", speaker: "Boris")]
    XCTAssertEqual(voices.shifting(voices[0], by: 1)?.map(\.id), ["b", "a", "c"])
    XCTAssertEqual(voices.shifting(voices[1], by: -1)?.map(\.id), ["b", "a", "c"])
    XCTAssertNil(voices.shifting(voices[1], by: 1))
    XCTAssertNil(voices.shifting(voices[0], by: -1))
  }

  func testSpeakerAndTitleComeFromTheFileName() {
    XCTAssertTrue(Voice.names(fromFile: "Анна - Сказка - часть 1.MP3") == ("Анна", "Сказка - часть 1"))
    XCTAssertTrue(Voice.names(fromFile: "Anna_–_Night__tale.mp3") == ("Anna", "Night tale"))
    XCTAssertTrue(Voice.names(fromFile: "note-1.mp3") == ("", "note-1"))
  }

  func testPartsCoverTheSoundWithoutGaps() {
    let size = WarpnetLimits.firstSoundPartBytes + WarpnetLimits.nextSoundPartBytes * 2 + 5
    let parts = SoundPart.all(of: size)
    XCTAssertEqual(parts.map { Int64($0.size) },
                   [WarpnetLimits.firstSoundPartBytes, WarpnetLimits.nextSoundPartBytes, WarpnetLimits.nextSoundPartBytes, 5])
    for part in parts {
      XCTAssertEqual(SoundPart(at: part.offset, of: size), part)
      XCTAssertEqual(SoundPart(at: part.offset + Int64(part.size) - 1, of: size), part)
    }
    XCTAssertEqual(SoundPart.all(of: 10), [SoundPart(offset: 0, size: 10)])
    XCTAssertTrue(SoundPart.all(of: 0).isEmpty)
  }

  func testPieceIsAskedOnceAndThenPlayedWithoutTheNode() async throws {
    let sound = Data((0 ..< 300).map { UInt8($0 % 256) })
    let binding = ScriptedBinding { _, _ in
      ScriptedNode.json(["offset": 0, "size": 300, "data": sound.base64EncodedString()] as [String: Any])
    }
    let voices = await makeVoices(binding)
    async let first = voices.sound(of: voice("a", size: 300), part)
    async let second = voices.sound(of: voice("a", size: 300), part)
    let loaded = try await [first, second]
    XCTAssertEqual(loaded, [sound, sound])
    XCTAssertEqual(binding.calls(to: ProtocolIds.PUBLIC_GET_VOICE_AUDIO).count, 1)

    let silent = ScriptedBinding { _, _ in "{}" }
    let saved = try await makeVoices(silent).sound(of: voice("a", size: 300), part)
    XCTAssertEqual(saved, sound)
    XCTAssertTrue(silent.calls(to: ProtocolIds.PUBLIC_GET_VOICE_AUDIO).isEmpty)
  }

  func testReplacedSoundIsForgotten() async {
    let store = VoiceStore(root: folder) { 1 << 30 }
    let router = await WarpnetRouter(session: ScriptedNode.pairedSession(ScriptedBinding { _, _ in
      ScriptedNode.json(["code": 500, "message": "voices: audio was replaced, start over"] as [String: Any])
    }))
    let long = voice("a", size: WarpnetLimits.firstSoundPartBytes + 300)
    let first = SoundPart(at: 0, of: long.size)
    await store.write(long.audioKey, first, Data(repeating: 1, count: first.size))
    let second = SoundPart(at: WarpnetLimits.firstSoundPartBytes, of: long.size)
    _ = try? await VoicesRepository(repository: router.repository, store: store).sound(of: long, second)
    let isKept = await store.has(long.audioKey, first)
    XCTAssertFalse(isKept)
  }

  func testDamagedPieceIsRefused() async {
    let voices = await makeVoices(ScriptedBinding { _, _ in ScriptedNode.json(["data": Data([1, 2]).base64EncodedString()]) })
    do {
      _ = try await voices.sound(of: voice("a", size: 300), part)
      XCTFail("a short piece was accepted")
    } catch {
      XCTAssertEqual(error as? VoiceError, .damaged)
    }
  }

  func testOnlyKnownNodeTextsAreShown() {
    let known = WarpnetError.protocolError(code: 500, message: "voices: not an mp3 file")
    XCTAssertEqual(VoiceFailure(known), .explained("Only mp3 files can be added"))
    XCTAssertEqual(VoiceFailure(WarpnetError.protocolError(code: 500, message: "badger: conflict")), .unknown)
    XCTAssertEqual(VoiceFailure(WarpnetError.notConnected), .noNode)
    XCTAssertEqual(VoiceFailure(VoiceError.tooLarge), .tooLarge)
  }

  func testFileIsUploadedWithItsName() async throws {
    let binding = ScriptedBinding { _, _ in
      ScriptedNode.json(["voice": ["id": "V", "title": "note"], "is_duplicate": true] as [String: Any])
    }
    let uploaded = try await makeVoices(binding).upload(Data([1, 2, 3]), named: "note.mp3")
    XCTAssertEqual(uploaded.voice.id, "V")
    XCTAssertTrue(uploaded.isDuplicate)
    let sent = binding.calls(to: ProtocolIds.PRIVATE_POST_UPLOAD_VOICE).first
    XCTAssertEqual(sent?["file_name"] as? String, "note.mp3")
    XCTAssertEqual(sent?["data"] as? String, Data([1, 2, 3]).base64EncodedString())
  }

  func testListIsShownFromThePhoneWhileTheNodeIsAway() async {
    let voices = await makeVoices(ScriptedBinding { _, _ in "{}" })
    var page = VoicesPage()
    page.voices = [voice("a")]
    page.total = 7
    await voices.save(page, as: "voices-anna")
    let saved = await voices.savedVoices("voices-anna")
    XCTAssertEqual(saved?.voices, [voice("a")])
    XCTAssertEqual(saved?.total, 7)
  }

  func testPostCarriesItsVoices() async throws {
    let binding = ScriptedBinding { route, _ in
      switch route {
      case ProtocolIds.PUBLIC_GET_USER:
        ScriptedNode.json(ScriptedNode.user(ScriptedNode.viewerId, "me"))
      case ProtocolIds.PRIVATE_POST_TWEET:
        ScriptedNode.json(ScriptedNode.tweet("T", by: ScriptedNode.viewerId))
      default:
        "{}"
      }
    }
    let router = await WarpnetRouter(session: ScriptedNode.pairedSession(binding))
    _ = try await router.route(Statuses.postStatus(json: StatusData(status: "hi", voices: [voice("a")])), method: .post)
    let sent = binding.calls(to: ProtocolIds.PRIVATE_POST_TWEET).first?["voices"] as? [[String: Any]]
    XCTAssertEqual(sent?.compactMap { $0["id"] as? String }, ["a"])
  }
}
