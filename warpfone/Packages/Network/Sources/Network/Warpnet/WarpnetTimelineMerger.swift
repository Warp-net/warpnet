import Foundation
import WarpnetTransport

/// Merges the home timeline from the local timeline and one source per
/// followed bridged account, each paging with its own cursor. A page pops the
/// newest head among the sources; a source that misses the page's deadline
/// sits that page out while its fetch keeps filling its buffer for the next.
actor WarpnetTimelineMerger {
  struct Source: Sendable {
    let id: String
    let isLocal: Bool
    let fetch: @Sendable (String) async throws -> WarpnetRepository.Page
  }

  private struct State {
    let source: Source
    var buffer: [WarpnetTweet] = []
    var cursor = ""
    var isExhausted = false
    var hasFailed = false
    var failures = 0
    var cycleFetches = 0
    var newest = Date.distantPast
    var inFlight: Task<Void, Never>?
  }

  // A source whose pages come back empty is refetched at most this often per page.
  static let maxFetchesPerCycle = 3
  // Failing this many pages in a row writes a source off.
  static let maxConsecutiveFailures = 2
  static let bridgedRefreshInterval: TimeInterval = 75

  private let pageSize: Int
  private let primeTimeout: Duration
  private let concurrency: Int
  private var states: [State] = []
  private var seen = Set<String>()
  private var generation = 0
  private var bridgedRefreshedAt = Date.distantPast

  init(pageSize: Int = 20, primeTimeout: Duration = .milliseconds(3500), concurrency: Int = 4) {
    self.pageSize = pageSize
    self.primeTimeout = primeTimeout
    self.concurrency = concurrency
  }

  var isPrimed: Bool {
    !states.isEmpty
  }

  func knows(_ statusId: String) -> Bool {
    seen.contains(statusId)
  }

  func reset(_ sources: [Source]) {
    generation += 1
    states = sources.map { State(source: $0) }
    seen = []
    bridgedRefreshedAt = Date()
  }

  func nextPage() async -> [WarpnetTweet] {
    let generation = generation
    let deadline = ContinuousClock.now + primeTimeout
    var late = Set<Int>()
    for index in states.indices {
      states[index].hasFailed = false
      states[index].cycleFetches = 0
    }
    var page: [WarpnetTweet] = []
    while page.count < pageSize {
      let empties = states.indices.filter { index in
        isLive(index) && !late.contains(index) && states[index].buffer.isEmpty
          && states[index].cycleFetches < Self.maxFetchesPerCycle
      }
      if !empties.isEmpty {
        let missed = await prime(empties, deadline: deadline)
        guard generation == self.generation else { return [] }
        late.formUnion(missed)
        continue
      }
      let heads = states.indices.filter { !states[$0].buffer.isEmpty }
      guard var best = heads.first else { break }
      for index in heads where Self.timestamp(states[index].buffer[0]) > Self.timestamp(states[best].buffer[0]) {
        best = index
      }
      let tweet = states[best].buffer.removeFirst()
      if seen.insert(WarpnetMapper.address(tweet).id).inserted {
        page.append(tweet)
      }
    }
    return page
  }

  /// Fetches the first page of each warm source again and keeps only what is
  /// newer than anything that source produced. Bridged sources take part at
  /// most once per `bridgedRefreshInterval`; a cold source is left to `nextPage`.
  func refreshNewest(now: Date = Date()) async -> [WarpnetTweet] {
    let generation = generation
    let includesBridged = now.timeIntervalSince(bridgedRefreshedAt) >= Self.bridgedRefreshInterval
    if includesBridged {
      bridgedRefreshedAt = now
    }
    let targets = states.indices.filter { index in
      (states[index].source.isLocal || includesBridged) && (states[index].newest > .distantPast || states[index].isExhausted)
    }
    var pages: [(Int, WarpnetRepository.Page)] = []
    for start in stride(from: 0, to: targets.count, by: concurrency) {
      let batch = targets[start ..< min(start + concurrency, targets.count)].map { ($0, states[$0].source.fetch) }
      pages += await withTaskGroup(of: (Int, WarpnetRepository.Page)?.self) { group in
        for (index, fetch) in batch {
          group.addTask { (try? await fetch("")).map { (index, $0) } }
        }
        var fetched: [(Int, WarpnetRepository.Page)] = []
        for await result in group {
          if let result {
            fetched.append(result)
          }
        }
        return fetched
      }
    }
    guard generation == self.generation else { return [] }
    var fresh: [WarpnetTweet] = []
    for (index, page) in pages {
      let newest = states[index].newest
      for tweet in page.tweets where Self.timestamp(tweet) > newest {
        states[index].newest = max(states[index].newest, Self.timestamp(tweet))
        if seen.insert(WarpnetMapper.address(tweet).id).inserted {
          fresh.append(tweet)
        }
      }
    }
    return fresh.sorted { Self.timestamp($0) > Self.timestamp($1) }
  }

  private func isLive(_ index: Int) -> Bool {
    let state = states[index]
    return !state.isExhausted && !state.hasFailed && state.failures < Self.maxConsecutiveFailures
  }

  /// Fetches for `list` in pool-sized batches; returns the sources that missed the deadline.
  private func prime(_ list: [Int], deadline: ContinuousClock.Instant) async -> Set<Int> {
    let generation = generation
    for start in stride(from: 0, to: list.count, by: concurrency) {
      guard ContinuousClock.now < deadline else {
        return Set(list[start...])
      }
      let tasks = list[start ..< min(start + concurrency, list.count)].map { fetchOnce($0) }
      let finished = await Self.finished(tasks, before: deadline)
      guard generation == self.generation else { return [] }
      if !finished {
        return Set(list.filter { isLive($0) && states[$0].buffer.isEmpty })
      }
    }
    return []
  }

  private func fetchOnce(_ index: Int) -> Task<Void, Never> {
    if let inFlight = states[index].inFlight {
      return inFlight
    }
    let generation = generation
    let fetch = states[index].source.fetch
    let cursor = states[index].cursor
    states[index].cycleFetches += 1
    let task = Task {
      let result: Result<WarpnetRepository.Page, Error>
      do {
        result = try await .success(fetch(cursor))
      } catch {
        result = .failure(error)
      }
      self.settle(index, generation: generation, result: result)
    }
    states[index].inFlight = task
    return task
  }

  private func settle(_ index: Int, generation: Int, result: Result<WarpnetRepository.Page, Error>) {
    guard generation == self.generation, states.indices.contains(index) else { return }
    states[index].inFlight = nil
    switch result {
    case let .success(page):
      for tweet in page.tweets {
        states[index].newest = max(states[index].newest, Self.timestamp(tweet))
      }
      states[index].buffer += page.tweets.filter { !$0.id.isEmpty }
      states[index].cursor = page.cursor.isEmpty ? WarpnetRepository.endCursor : page.cursor
      states[index].isExhausted = states[index].cursor == WarpnetRepository.endCursor
      states[index].failures = 0
    case .failure:
      states[index].hasFailed = true
      states[index].failures += 1
    }
  }

  private static func timestamp(_ tweet: WarpnetTweet) -> Date {
    WarpnetFormat.date(fromRFC3339: tweet.createdAt) ?? .distantPast
  }

  /// True when every task finished before the deadline; the tasks keep running either way.
  private static func finished(_ tasks: [Task<Void, Never>], before deadline: ContinuousClock.Instant) async -> Bool {
    let gate = Gate()
    let waiter = Task {
      for task in tasks {
        await task.value
      }
      gate.open(true)
    }
    let timer = Task {
      try? await Task.sleep(until: deadline, clock: .continuous)
      gate.open(false)
    }
    let result = await gate.wait()
    waiter.cancel()
    timer.cancel()
    return result
  }
}

/// Opens once; whoever opens it first decides the value.
private final class Gate: @unchecked Sendable {
  private let lock = NSLock()
  private var value: Bool?
  private var waiter: CheckedContinuation<Bool, Never>?

  func open(_ newValue: Bool) {
    lock.lock()
    guard value == nil else {
      lock.unlock()
      return
    }
    value = newValue
    let pending = waiter
    waiter = nil
    lock.unlock()
    pending?.resume(returning: newValue)
  }

  func wait() async -> Bool {
    await withCheckedContinuation { continuation in
      lock.lock()
      if let value {
        lock.unlock()
        continuation.resume(returning: value)
      } else {
        waiter = continuation
        lock.unlock()
      }
    }
  }
}
