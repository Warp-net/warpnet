import Foundation
import Models
import Network
import Observation

@MainActor
@Observable public class VoiceCopier {
  public enum State {
    case none, copying, waiting, added

    public init(of voice: Voice) {
      self = voice.isWaiting ? .waiting : voice.isCopying ? .copying : .added
    }
  }

  public static let shared = VoiceCopier()

  private static let checkInterval = Swift.Duration.seconds(2)

  private var states: [String: State] = [:]

  @ObservationIgnored private var node: VoicesRepository?
  @ObservationIgnored private var watched: [String: Voice] = [:]
  @ObservationIgnored private var watching: Task<Void, Never>?

  private init() {}

  public func setClient(_ client: Client) {
    node = client.voices
  }

  public func state(of voice: Voice) -> State {
    if let known = states[voice.audioKey] { return known }
    if voice.isAdded { return .added }
    return voice.isCopying ? State(of: voice) : .none
  }

  public func add(_ voice: Voice) {
    guard let node else { return }
    states[voice.audioKey] = .copying
    Task {
      do {
        let state = try await State(of: node.copy(voice))
        states[voice.audioKey] = state
        HapticManager.shared.fireHaptic(.notification(.success))
        if state != .added { watch(voice) }
      } catch {
        states[voice.audioKey] = nil
        VoicePlayer.shared.message = error.voiceText(or: "warpnet.voices.error.add")
      }
    }
  }

  public func resume(_ voice: Voice) {
    guard voice.isCopying, states[voice.audioKey] == nil else { return }
    states[voice.audioKey] = State(of: voice)
    watch(voice)
  }

  public func forget(_ voice: Voice) {
    watched[voice.audioKey] = nil
    states[voice.audioKey] = nil
  }

  public func reset() {
    watching?.cancel()
    watching = nil
    watched = [:]
    states = [:]
  }

  private func watch(_ voice: Voice) {
    watched[voice.audioKey] = voice
    guard watching == nil else { return }
    watching = Task {
      while !watched.isEmpty {
        try? await Task.sleep(for: Self.checkInterval)
        for voice in Array(watched.values) {
          guard let own = try? await node?.copy(voice), !Task.isCancelled, watched[voice.audioKey] != nil else { continue }
          let state = State(of: own)
          states[voice.audioKey] = state
          if state == .added { watched[voice.audioKey] = nil }
        }
        if Task.isCancelled { return }
      }
      watching = nil
    }
  }
}
