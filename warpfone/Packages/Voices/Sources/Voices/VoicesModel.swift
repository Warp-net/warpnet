import Env
import Foundation
import Models
import Network
import Observation

@MainActor
@Observable public class VoicesModel {
  private(set) var isUpdates = false
  private(set) var page = VoicesPage()
  private(set) var isLoading = false
  private(set) var isFailed = false

  var isUploading = false
  var edited: Voice?
  var editedAlbum: Voice?
  var removed: Voice?

  @ObservationIgnored private let userId: String
  @ObservationIgnored private let player = VoicePlayer.shared
  @ObservationIgnored private var node: VoicesRepository?
  @ObservationIgnored private var loading: Task<Void, Never>?

  public init(userId: String) {
    self.userId = userId
  }

  private var ownId: String {
    CurrentAccount.shared.account?.id ?? ""
  }

  var isSelf: Bool {
    userId == ownId
  }

  var isCopying: Bool {
    isSelf && !isUpdates && page.voices.contains(where: \.isCopying)
  }

  var list: VoiceList {
    VoiceList(id: listId, voices: page.voices, loadMore: page.hasMore ? loader(isUpdates) : nil)
  }

  func list(of voices: [Voice], isSame: @escaping (Voice, Voice) -> Bool) -> VoiceList {
    guard let first = voices.first, let start = page.voices.firstIndex(of: first) else { return list }
    let id = "\(listId)-\(first.key)-\(voices.count)"
    guard page.hasMore, start + voices.count == page.voices.count else { return VoiceList(id: id, voices: voices) }
    let load = loader(false)
    return VoiceList(id: id, voices: voices) { offset in
      var more = try await load(start + offset)
      let same = Array(more.voices.prefix { isSame($0, first) })
      more.hasMore = more.hasMore && same.count == more.voices.count
      more.voices = same
      return more
    }
  }

  func open(_ client: Client) {
    guard node == nil else { return }
    node = client.voices
    show(updates: false)
  }

  func show(updates: Bool) {
    isUpdates = updates
    page = VoicesPage()
    load { [self] in
      if let saved = await node?.savedVoices(listId) {
        try Task.checkCancellation()
        page = saved
      }
      try await fetch(from: 0)
    }
  }

  public func refresh() async {
    guard node != nil else { return }
    load { [self] in try await reload() }
    await loading?.value
  }

  func loadMore() {
    guard !isLoading, !isFailed, page.hasMore else { return }
    load { [self] in try await fetch(from: page.voices.count) }
  }

  func watchCopying() async {
    while !Task.isCancelled {
      try? await Task.sleep(for: .seconds(2))
      if !isLoading, !Task.isCancelled { try? await reload() }
    }
  }

  func saved(_ voice: Voice) {
    player.update(voice)
    Task { await refresh() }
  }

  func delete(_ voice: Voice) {
    change("warpnet.voices.error.delete") { [self] in
      try await node?.delete(voice)
      player.forget(voice)
      VoiceCopier.shared.forget(voice)
      var left = page
      left.voices.removeAll { $0.key == voice.key }
      left.total -= 1
      await keep(left)
    }
  }

  func move(_ voice: Voice, by step: Int) {
    change("warpnet.voices.error.order") { [self] in
      if step > 0, page.hasMore, page.voices.last?.key == voice.key { try await fetch(from: page.voices.count) }
      guard let moved = page.voices.shifting(voice, by: step),
            let place = moved.firstIndex(where: { $0.key == voice.key })
      else { return }
      let next = moved.dropFirst(place + 1).first
      try await node?.move(voice, before: next.flatMap { $0.isSameAlbum(as: voice) ? $0 : nil })
      var changed = page
      changed.voices = moved
      await keep(changed)
      player.relist(list)
    }
  }

  func renameAlbum(of voice: Voice, to title: String) {
    change("warpnet.voices.error.save") { [self] in
      try await node?.renameAlbum(of: voice, to: title)
      try await reload()
    }
  }

  func deleteAlbum(of voice: Voice) {
    change("warpnet.voices.error.save") { [self] in
      try await node?.deleteAlbum(of: voice)
      try await reload()
    }
  }

  private var listId: String {
    isUpdates ? "updates-\(ownId)" : "voices-\(userId)"
  }

  private func loader(_ isUpdates: Bool) -> @MainActor (_ offset: Int) async throws -> VoicesPage {
    { [node, userId] offset in
      guard let node else { throw CancellationError() }
      return isUpdates ? try await node.updates(from: offset) : try await node.voices(of: userId, from: offset)
    }
  }

  private func load(_ work: @escaping @MainActor () async throws -> Void) {
    loading?.cancel()
    isLoading = true
    isFailed = false
    loading = Task {
      do {
        try await work()
      } catch {
        if !Task.isCancelled { isFailed = true }
      }
      if !Task.isCancelled { isLoading = false }
    }
  }

  private func fetch(from offset: Int) async throws {
    let wanted = isUpdates
    var fresh = try await loader(wanted)(offset)
    try Task.checkCancellation()
    guard wanted == isUpdates, !isAway(fresh) else { return }
    if offset > 0 { fresh.voices = page.voices.adding(fresh.voices) }
    await keep(fresh)
  }

  private func reload() async throws {
    let wanted = isUpdates
    let load = loader(wanted)
    var fresh = try await load(0)
    while fresh.hasMore, fresh.voices.count < page.voices.count {
      var more = try await load(fresh.voices.count)
      more.voices = fresh.voices.adding(more.voices)
      if more.voices.count == fresh.voices.count { break }
      fresh = more
    }
    try Task.checkCancellation()
    guard wanted == isUpdates, !isAway(fresh) else { return }
    await keep(fresh)
    player.relist(list)
  }

  private func isAway(_ fresh: VoicesPage) -> Bool {
    guard fresh.isOffline, fresh.voices.isEmpty, !page.voices.isEmpty else { return false }
    page.isOffline = true
    page.hasMore = false
    return true
  }

  private func keep(_ page: VoicesPage) async {
    self.page = page
    await node?.save(page, as: listId)
  }

  private func change(_ failure: String.LocalizationValue, _ work: @escaping @MainActor () async throws -> Void) {
    Task {
      do {
        try await work()
      } catch {
        player.message = error.voiceText(or: failure)
      }
    }
  }
}
