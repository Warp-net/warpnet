import AVFoundation
import Combine
import MediaPlayer
import Models
import Network
import Observation
import UIKit

public struct VoiceList {
  public let id: String
  public let voices: [Voice]
  public let loadMore: (@MainActor (_ offset: Int) async throws -> VoicesPage)?

  public init(id: String, voices: [Voice], loadMore: (@MainActor (_ offset: Int) async throws -> VoicesPage)? = nil) {
    self.id = id
    self.voices = voices
    self.loadMore = loadMore
  }
}

@MainActor
@Observable public class VoicePlayer {
  public enum RepeatMode {
    case off, all, one
  }

  public static let shared = VoicePlayer()

  private static let restartAfter = 3.0
  private static let statusInterval = 60
  private static let giveUpDelay = Swift.Duration.seconds(30)

  public private(set) var voice: Voice? {
    didSet { shareStatus() }
  }

  public private(set) var isPlaying = false {
    didSet {
      guard oldValue != isPlaying else { return }
      onPlayingChanged(isPlaying)
      shareStatus()
      prepareAhead()
    }
  }

  public private(set) var isLoading = false {
    didSet {
      guard oldValue != isLoading else { return }
      stayAwake(isLoading)
      watchStall()
    }
  }

  public private(set) var isShared = false {
    didSet { shareStatus() }
  }

  public private(set) var isShuffled = false
  public private(set) var repeatMode = RepeatMode.off
  public var message: String?

  private var seekTarget: Double?

  @ObservationIgnored public var onPlayingChanged: @MainActor (Bool) -> Void = { _ in }

  @ObservationIgnored private let player = AVPlayer()
  @ObservationIgnored private var node: VoicesRepository?
  @ObservationIgnored private var loader: VoiceLoader?
  @ObservationIgnored private var list = VoiceList(id: "", voices: [])
  @ObservationIgnored private var queue: [Voice] = []
  @ObservationIgnored private var isWanted = false
  @ObservationIgnored private var isAtEnd = false
  @ObservationIgnored private var pageTask: Task<Void, Never>?
  @ObservationIgnored private var statusTask: Task<Void, Never>?
  @ObservationIgnored private var stallTask: Task<Void, Never>?
  @ObservationIgnored private var prepareTask: Task<Void, Never>?
  @ObservationIgnored private var prepared: [Voice] = []
  @ObservationIgnored private var failed: Set<String> = []
  @ObservationIgnored private var sharedVoice: Voice?
  @ObservationIgnored private var awakeId = UIBackgroundTaskIdentifier.invalid
  @ObservationIgnored private var observers: Set<AnyCancellable> = []

  private init() {
    player.actionAtItemEnd = .none
    observePlayer()
    observeSound()
    acceptRemoteCommands()
  }

  public var position: Double {
    if let seekTarget { return seekTarget }
    let seconds = player.currentTime().seconds
    return voice == nil || !seconds.isFinite ? 0 : max(0, seconds)
  }

  public func setClient(_ client: Client) {
    node = client.voices
  }

  public func play(_ voice: Voice, from list: VoiceList) {
    failed = []
    guard self.voice?.key != voice.key else {
      toggle()
      self.list = VoiceList(id: list.id, voices: self.list.voices)
      relist(list)
      return
    }
    pageTask?.cancel()
    pageTask = nil
    self.list = list
    queue = list.voices
    self.voice = voice
    if isShuffled { shuffle() }
    start(voice)
  }

  public func toggle() {
    guard let voice else { return }
    failed = []
    if isPlaying {
      pause()
    } else if player.currentItem == nil || player.currentItem?.status == .failed {
      start(voice)
    } else {
      resume()
    }
  }

  public func next() {
    failed = []
    guard let following = neighbour(1) ?? queue.first else { return }
    start(following)
  }

  public func previous() {
    failed = []
    if position < Self.restartAfter, let preceding = neighbour(-1) {
      start(preceding)
    } else {
      seek(to: 0)
    }
  }

  public func seek(to seconds: Double) {
    seekTarget = seconds
    Task {
      await player.seek(to: CMTime(seconds: seconds, preferredTimescale: 1000))
      if seekTarget == seconds { seekTarget = nil }
      showNowPlaying()
    }
  }

  public func toggleShuffle() {
    isShuffled.toggle()
    if isShuffled {
      shuffle()
      loadAhead()
    } else {
      queue = list.voices
      prepareAhead()
    }
  }

  public func toggleRepeat() {
    repeatMode = switch repeatMode {
    case .off: .all
    case .all: .one
    case .one: .off
    }
    prepareAhead()
  }

  public func toggleShared() {
    isShared.toggle()
  }

  public func stop() {
    guard voice != nil else { return }
    pageTask?.cancel()
    pageTask = nil
    halt()
    queue = []
    list = VoiceList(id: "", voices: [])
    voice = nil
    MPNowPlayingInfoCenter.default().nowPlayingInfo = nil
    releaseSound()
  }

  public func reset() {
    stop()
    isShared = false
  }

  public func relist(_ fresh: VoiceList) {
    guard fresh.id == list.id, let voice, let current = fresh.voices.first(where: { $0.key == voice.key }) else { return }
    if isShuffled {
      let cards = Dictionary(fresh.voices.map { ($0.key, $0) }, uniquingKeysWith: { first, _ in first })
      let kept = queue.compactMap { cards[$0.key] }
      queue = kept + kept.adding(fresh.voices).dropFirst(kept.count).shuffled()
    } else {
      queue = fresh.voices
    }
    list = fresh
    self.voice = current
    prepareAhead()
  }

  public func update(_ voice: Voice) {
    let renew = { (old: Voice) in old.key == voice.key ? voice : old }
    list = VoiceList(id: list.id, voices: list.voices.map(renew), loadMore: list.loadMore)
    queue = queue.map(renew)
    guard self.voice?.key == voice.key else { return }
    self.voice = voice
    showNowPlaying()
  }

  public func forget(_ voice: Voice) {
    guard self.voice?.key != voice.key else {
      stop()
      return
    }
    list = VoiceList(id: list.id, voices: list.voices.filter { $0.key != voice.key }, loadMore: list.loadMore)
    queue.removeAll { $0.key == voice.key }
  }

  private func start(_ voice: Voice) {
    guard let node else { return }
    self.voice = voice
    seekTarget = nil
    isAtEnd = false
    let loader = VoiceLoader(voice, from: node)
    self.loader = loader
    player.replaceCurrentItem(with: loader.makeItem())
    resume()
    showNowPlaying()
    loadAhead()
    watchStall()
    prepareAhead()
  }

  private func resume() {
    isWanted = true
    takeSound()
    player.play()
  }

  private func pause() {
    isWanted = false
    player.pause()
  }

  private func neighbour(_ step: Int) -> Voice? {
    guard let place = queue.firstIndex(where: { $0.key == voice?.key }), queue.indices.contains(place + step) else { return nil }
    return queue[place + step]
  }

  private func shuffle() {
    guard let voice else { return }
    queue = [voice] + list.voices.filter { $0.key != voice.key }.shuffled()
    prepareAhead()
  }

  private func finished() {
    if repeatMode == .one {
      seek(to: 0)
      resume()
    } else if let following = neighbour(1) ?? (repeatMode == .all ? queue.first : nil) {
      start(following)
    } else if pageTask != nil {
      isAtEnd = true
    } else {
      pause()
      seek(to: 0)
    }
  }

  private func halt() {
    isWanted = false
    stallTask?.cancel()
    player.pause()
    player.replaceCurrentItem(with: nil)
    loader = nil
  }

  private func giveUp() async {
    guard let voice, isWanted else { return }
    failed.insert(voice.key)
    if findAvailable() == nil, repeatMode != .one { _ = await loadPage() }
    guard self.voice?.key == voice.key, isWanted else { return }
    if let next = findAvailable() {
      start(next)
      message = String(localized: "warpnet.voices.skipped-\(voice.name)")
    } else {
      halt()
      message = String(localized: "warpnet.voices.error.play-\(voice.name)")
    }
  }

  private func findAvailable() -> Voice? {
    guard repeatMode != .one, let place = queue.firstIndex(where: { $0.key == voice?.key }) else { return nil }
    let following = queue[(place + 1)...] + (repeatMode == .all ? queue[..<place] : [])
    return following.first { !failed.contains($0.key) }
  }

  private func watchStall() {
    stallTask?.cancel()
    guard isLoading else { return }
    stallTask = Task {
      try? await Task.sleep(for: Self.giveUpDelay)
      if loader?.hasFailed != true { try? await Task.sleep(for: Self.giveUpDelay) }
      if !Task.isCancelled { await giveUp() }
    }
  }

  private func prepareAhead() {
    let following = repeatMode == .one ? nil : neighbour(1) ?? (repeatMode == .all ? queue.first : nil)
    let wanted = isPlaying ? [voice, following].compactMap { $0 } : []
    guard wanted.map(\.audioKey) != prepared.map(\.audioKey) else { return }
    prepared = wanted
    prepareTask?.cancel()
    guard let node else { return }
    prepareTask = Task {
      for voice in wanted where !Task.isCancelled {
        await node.prepare(voice)
      }
    }
  }

  private func loadAhead() {
    let isNearEnd = isShuffled || neighbour(2) == nil
    guard list.loadMore != nil, isNearEnd, pageTask == nil else { return }
    pageTask = Task {
      while await loadPage(), isShuffled {}
      guard !Task.isCancelled else { return }
      pageTask = nil
      if isAtEnd { finished() }
    }
  }

  private func loadPage() async -> Bool {
    let shown = list.voices
    guard let loadMore = list.loadMore, let page = try? await loadMore(shown.count), !Task.isCancelled else { return false }
    let voices = shown.adding(page.voices)
    let isGrown = voices.count > shown.count
    relist(VoiceList(id: list.id, voices: voices, loadMore: isGrown && page.hasMore ? loadMore : nil))
    return isGrown && list.voices.count == voices.count
  }

  private func shareStatus() {
    let shown = isShared && isPlaying ? voice : nil
    guard let node, shown?.key != sharedVoice?.key else { return }
    sharedVoice = shown
    statusTask?.cancel()
    statusTask = Task {
      repeat {
        try? await node.setStatus(shown)
        try? await Task.sleep(for: .seconds(Self.statusInterval))
      } while shown != nil && !Task.isCancelled
    }
  }

  private func stayAwake(_ isNeeded: Bool) {
    if awakeId != .invalid {
      UIApplication.shared.endBackgroundTask(awakeId)
      awakeId = .invalid
    }
    guard isNeeded else { return }
    awakeId = UIApplication.shared.beginBackgroundTask { [weak self] in
      self?.stayAwake(false)
    }
  }
}

extension VoicePlayer {
  private func observePlayer() {
    player.publisher(for: \.timeControlStatus)
      .receive(on: DispatchQueue.main)
      .sink { [weak self] status in
        MainActor.assumeIsolated {
          self?.isPlaying = status != .paused
          self?.isLoading = status == .waitingToPlayAtSpecifiedRate
          if status == .playing { self?.failed = [] }
          self?.showNowPlaying()
        }
      }
      .store(in: &observers)
    player.publisher(for: \.currentItem?.status)
      .receive(on: DispatchQueue.main)
      .sink { [weak self] status in
        guard status == .failed else { return }
        MainActor.assumeIsolated {
          if let self, self.player.currentItem?.status == .failed { Task { await self.giveUp() } }
        }
      }
      .store(in: &observers)
    observe(.AVPlayerItemDidPlayToEndTime) { player, note in
      if player.isCurrent(note) { player.finished() }
    }
    observe(.AVPlayerItemFailedToPlayToEndTime) { player, note in
      if player.isCurrent(note) { Task { await player.giveUp() } }
    }
  }

  private func observeSound() {
    observe(AVAudioSession.interruptionNotification) { player, note in
      let info = note.userInfo ?? [:]
      let options = AVAudioSession.InterruptionOptions(rawValue: info[AVAudioSessionInterruptionOptionKey] as? UInt ?? 0)
      guard info[AVAudioSessionInterruptionTypeKey] as? UInt == AVAudioSession.InterruptionType.ended.rawValue,
            options.contains(.shouldResume), player.isWanted
      else { return }
      player.resume()
    }
    observe(AVAudioSession.routeChangeNotification) { player, note in
      let reason = (note.userInfo?[AVAudioSessionRouteChangeReasonKey] as? UInt).flatMap(AVAudioSession.RouteChangeReason.init)
      let isTakenByVideo = reason == .categoryChange && AVAudioSession.sharedInstance().mode != .spokenAudio
      if player.isWanted, isTakenByVideo || reason == .oldDeviceUnavailable { player.pause() }
    }
  }

  private func observe(_ name: Foundation.Notification.Name,
                       _ handle: @escaping @MainActor (VoicePlayer, Foundation.Notification) -> Void)
  {
    NotificationCenter.default.publisher(for: name)
      .receive(on: DispatchQueue.main)
      .sink { [weak self] note in
        MainActor.assumeIsolated {
          if let self { handle(self, note) }
        }
      }
      .store(in: &observers)
  }

  private func isCurrent(_ note: Foundation.Notification) -> Bool {
    guard let item = note.object as? AVPlayerItem else { return false }
    return item === player.currentItem
  }

  private func takeSound() {
    let session = AVAudioSession.sharedInstance()
    try? session.setCategory(.playback, mode: .spokenAudio)
    try? session.setActive(true)
  }

  private func releaseSound() {
    let session = AVAudioSession.sharedInstance()
    guard session.mode == .spokenAudio else { return }
    try? session.setActive(false, options: .notifyOthersOnDeactivation)
    try? session.setCategory(.ambient, options: .mixWithOthers)
    try? session.setActive(true)
  }

  private func acceptRemoteCommands() {
    let center = MPRemoteCommandCenter.shared()
    accept(center.playCommand) { player, _ in if !player.isPlaying { player.toggle() } }
    accept(center.pauseCommand) { player, _ in player.pause() }
    accept(center.togglePlayPauseCommand) { player, _ in player.toggle() }
    accept(center.nextTrackCommand) { player, _ in player.next() }
    accept(center.previousTrackCommand) { player, _ in player.previous() }
    accept(center.changePlaybackPositionCommand) { player, seconds in
      if let seconds { player.seek(to: seconds) }
    }
  }

  private func accept(_ command: MPRemoteCommand, _ handle: @escaping @MainActor @Sendable (VoicePlayer, Double?) -> Void) {
    command.addTarget { event in
      let seconds = (event as? MPChangePlaybackPositionCommandEvent)?.positionTime
      Task { @MainActor in
        handle(.shared, seconds)
      }
      return .success
    }
  }

  private func showNowPlaying() {
    guard let voice else { return }
    MPNowPlayingInfoCenter.default().nowPlayingInfo = [
      MPMediaItemPropertyTitle: voice.title,
      MPMediaItemPropertyArtist: voice.speaker,
      MPMediaItemPropertyAlbumTitle: voice.album,
      MPMediaItemPropertyPlaybackDuration: Double(voice.durationMs) / 1000,
      MPNowPlayingInfoPropertyElapsedPlaybackTime: position,
      MPNowPlayingInfoPropertyPlaybackRate: isPlaying && !isLoading ? 1.0 : 0.0,
    ]
  }
}

public extension Error {
  func voiceText(or fallback: String.LocalizationValue) -> String {
    switch VoiceFailure(self) {
    case .tooLarge: String(localized: "warpnet.voices.error.too-large")
    case .noNode: String(localized: "warpnet.voices.error.no-node")
    case let .explained(text): text
    case .unknown: String(localized: fallback)
    }
  }
}
