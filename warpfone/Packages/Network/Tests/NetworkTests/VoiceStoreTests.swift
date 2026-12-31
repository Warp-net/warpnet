@testable import Network
import XCTest

final class VoiceStoreTests: XCTestCase {
  private final class Settings: @unchecked Sendable {
    var limit: Int64 = 1000
    var time = Date(timeIntervalSince1970: 1_000_000)
  }

  private let settings = Settings()
  private let folder = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)

  override func tearDown() {
    try? FileManager.default.removeItem(at: folder)
  }

  private func makeStore() -> VoiceStore {
    let settings = settings
    return VoiceStore(root: folder.appending(path: "voices"), now: {
      settings.time += 10
      return settings.time
    }) { settings.limit }
  }

  private func key(_ letter: Character) -> String {
    String(repeating: letter, count: 64)
  }

  private func part(_ index: Int, _ size: Int) -> SoundPart {
    SoundPart(offset: Int64(index) * 1000, size: size)
  }

  private func bytes(_ count: Int) -> Data {
    Data(repeating: 7, count: count)
  }

  private func sizes(_ store: VoiceStore, _ letters: String, _ size: Int = 300) async -> String {
    var kept = ""
    for letter in letters where await store.read(key(letter), part(0, size)) != nil {
      kept.append(letter)
    }
    return kept
  }

  func testPieceIsReadBackOnlyWithTheExpectedSize() async {
    let store = makeStore()
    await store.write(key("a"), part(0, 100), bytes(100))
    let same = await store.read(key("a"), part(0, 100))
    let other = await store.read(key("a"), part(0, 99))
    let missing = await store.read(key("a"), part(1, 100))
    XCTAssertEqual(same, bytes(100))
    XCTAssertNil(other)
    XCTAssertNil(missing)
  }

  func testLimitIsNeverExceededAndTheLeastRecentlyPlayedGoesFirst() async {
    let store = makeStore()
    for letter in "abc" {
      await store.write(key(letter), part(0, 300), bytes(300))
    }
    _ = await store.read(key("a"), part(0, 300))
    await store.write(key("d"), part(0, 300), bytes(300))
    let used = await store.usedBytes()
    let kept = await sizes(store, "abcd")
    XCTAssertLessThanOrEqual(used, settings.limit)
    XCTAssertEqual(kept, "acd")
  }

  func testFileLargerThanTheLimitDoesNotThrowItselfOut() async {
    let store = makeStore()
    for index in 0 ..< 5 {
      await store.write(key("a"), part(index, 300), bytes(300))
    }
    let used = await store.usedBytes()
    let first = await store.read(key("a"), part(0, 300))
    let last = await store.read(key("a"), part(4, 300))
    XCTAssertEqual(used, 900)
    XCTAssertNotNil(first)
    XCTAssertNil(last)
  }

  func testSmallerLimitShrinksTheStoreAtOnce() async {
    let store = makeStore()
    for letter in "abc" {
      await store.write(key(letter), part(0, 300), bytes(300))
    }
    settings.limit = 300
    await store.shrink()
    let used = await store.usedBytes()
    let kept = await sizes(store, "abc")
    XCTAssertEqual(used, 300)
    XCTAssertEqual(kept, "c")
  }

  func testUsedSizeSurvivesARestart() async {
    await makeStore().write(key("a"), part(0, 300), bytes(300))
    let used = await makeStore().usedBytes()
    XCTAssertEqual(used, 300)
  }

  func testWrongKeyNeverBecomesAPath() async throws {
    let store = makeStore()
    await store.write("../../evil", part(0, 10), bytes(10))
    await store.writeList("../list", ["one"])
    let piece = await store.read("../../evil", part(0, 10))
    let list: [String]? = await store.readList("../list")
    XCTAssertNil(piece)
    XCTAssertEqual(list, ["one"])
    XCTAssertEqual(try FileManager.default.contentsOfDirectory(atPath: folder.path), ["voices"])
  }

  func testClearingRemovesSoundsAndLists() async {
    let store = makeStore()
    await store.write(key("a"), part(0, 300), bytes(300))
    await store.writeList("voices", ["one"])
    await store.clear()
    let used = await store.usedBytes()
    let list: [String]? = await store.readList("voices")
    XCTAssertEqual(used, 0)
    XCTAssertNil(list)
    await store.write(key("a"), part(0, 300), bytes(300))
    let again = await store.usedBytes()
    XCTAssertEqual(again, 300)
  }
}
