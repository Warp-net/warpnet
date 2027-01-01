import Foundation

public actor VoiceStore {
  public static let limitKey = "voice_cache_mb"
  public static let defaultLimit = 1000
  public static let shared = VoiceStore(root: URL.applicationSupportDirectory.appending(path: "voices")) {
    let megabytes = UserDefaults.standard.object(forKey: limitKey) as? Int ?? defaultLimit
    return Int64(megabytes) * 1_000_000
  }

  private static let maxLists = 100
  private static let minFreeBytes: Int64 = 200 << 20

  private let sounds: URL
  private let lists: URL
  private let root: URL
  private let limit: @Sendable () -> Int64
  private let now: @Sendable () -> Date
  private let files = FileManager.default
  private var used: Int64?

  init(root: URL, now: @escaping @Sendable () -> Date = { Date() }, limit: @escaping @Sendable () -> Int64) {
    self.root = root
    sounds = root.appending(path: "sounds")
    lists = root.appending(path: "lists")
    self.now = now
    self.limit = limit
  }

  public func usedBytes() -> Int64 {
    if let used { return used }
    let total = contents(of: sounds).flatMap(contents(of:)).reduce(0) { $0 + size(of: $1) }
    used = total
    return total
  }

  public func shrink() {
    _ = makeRoom(for: 0, keeping: "")
  }

  public func clear() {
    try? files.removeItem(at: root)
    used = nil
  }

  func has(_ audioKey: String, _ part: SoundPart) -> Bool {
    partFile(audioKey, part).map { size(of: $0) == Int64(part.size) } ?? false
  }

  func read(_ audioKey: String, _ part: SoundPart) -> Data? {
    guard let file = partFile(audioKey, part), has(audioKey, part) else { return nil }
    touch(file.deletingLastPathComponent())
    return try? Data(contentsOf: file)
  }

  func write(_ audioKey: String, _ part: SoundPart, _ sound: Data) {
    guard let file = partFile(audioKey, part), !has(audioKey, part), makeRoom(for: Int64(sound.count), keeping: audioKey) else { return }
    let folder = file.deletingLastPathComponent()
    makeFolder(folder)
    guard hasFreeDisk(at: folder) else { return }
    let before = usedBytes()
    let replaced = size(of: file)
    do {
      try sound.write(to: file, options: .atomic)
      used = before - replaced + Int64(sound.count)
    } catch {
      used = nil
    }
    touch(folder)
  }

  func drop(_ audioKey: String) {
    guard let file = partFile(audioKey, SoundPart(at: 0, of: 1)) else { return }
    try? files.removeItem(at: file.deletingLastPathComponent())
    used = nil
  }

  func readList<List: Decodable>(_ name: String) -> List? {
    guard let data = try? Data(contentsOf: listFile(name)) else { return nil }
    return try? JSONDecoder().decode(List.self, from: data)
  }

  func writeList(_ name: String, _ list: some Encodable) {
    makeFolder(lists)
    let file = listFile(name)
    do {
      try JSONEncoder().encode(list).write(to: file, options: .atomic)
      touch(file)
    } catch {
      try? files.removeItem(at: file)
    }
    for old in newestFirst(contents(of: lists)).dropFirst(Self.maxLists) {
      try? files.removeItem(at: old)
    }
  }

  private func makeFolder(_ folder: URL) {
    try? files.createDirectory(at: folder, withIntermediateDirectories: true)
    var root = root
    var values = URLResourceValues()
    values.isExcludedFromBackup = true
    try? root.setResourceValues(values)
  }

  private func makeRoom(for size: Int64, keeping audioKey: String) -> Bool {
    let target = limit() - size
    if usedBytes() <= target { return true }
    let folders = newestFirst(contents(of: sounds)).reversed().filter { $0.lastPathComponent != audioKey }
    for folder in folders {
      try? files.removeItem(at: folder)
      used = nil
      if usedBytes() <= target { return true }
    }
    return false
  }

  private func hasFreeDisk(at folder: URL) -> Bool {
    let attributes = try? files.attributesOfFileSystem(forPath: folder.path)
    guard let free = (attributes?[.systemFreeSize] as? NSNumber)?.int64Value else { return false }
    return free >= Self.minFreeBytes
  }

  private func partFile(_ audioKey: String, _ part: SoundPart) -> URL? {
    let isKey = audioKey.utf8.count == 64 && audioKey.utf8.allSatisfy { (48 ... 57).contains($0) || (97 ... 102).contains($0) }
    return isKey ? sounds.appending(path: audioKey).appending(path: String(part.offset)) : nil
  }

  private func listFile(_ name: String) -> URL {
    let safe = name.map { $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "-") ? $0 : "_" }
    return lists.appending(path: "\(String(safe)).json")
  }

  private func contents(of folder: URL) -> [URL] {
    (try? files.contentsOfDirectory(at: folder, includingPropertiesForKeys: nil)) ?? []
  }

  private func size(of file: URL) -> Int64 {
    let attributes = try? files.attributesOfItem(atPath: file.path)
    return (attributes?[.size] as? NSNumber)?.int64Value ?? 0
  }

  private func touch(_ file: URL) {
    try? files.setAttributes([.modificationDate: now()], ofItemAtPath: file.path)
  }

  private func newestFirst(_ found: [URL]) -> [URL] {
    let dated = found.map { file in
      let attributes = try? files.attributesOfItem(atPath: file.path)
      return (file, attributes?[.modificationDate] as? Date ?? .distantPast)
    }
    return dated.sorted { $0.1 > $1.1 }.map(\.0)
  }
}
