import DesignSystem
import Env
import Models
import Network
import SwiftUI

@MainActor
public struct FoundVoicesView: View {
  private enum Progress: Equatable {
    case idle, short, asking, limited, done
    case failed(String)
  }

  private static let minLetters = 3

  @Environment(Client.self) private var client
  @Environment(Theme.self) private var theme

  @State private var near: [Voice] = []
  @State private var network: [Voice] = []
  @State private var progress = Progress.idle

  private let query: String

  public init(query: String) {
    self.query = query.trimmingCharacters(in: .whitespacesAndNewlines)
  }

  private var list: VoiceList {
    VoiceList(id: "search-\(query)", voices: near.adding(network))
  }

  public var body: some View {
    Group {
      makeSection("warpnet.voices.search.near", near)
      makeSection("warpnet.voices.search.network", network)
      switch progress {
      case .idle: VoiceNotice(text: "warpnet.voices.search.idle")
      case .short: VoiceNotice(text: "warpnet.voices.search.short")
      case .asking: VoiceNotice(text: "warpnet.voices.search.asking")
      case .limited: VoiceNotice(text: "warpnet.voices.search.limited")
      case let .failed(text): VoiceNotice(text: "\(text)")
      case .done:
        if near.isEmpty, network.isEmpty { VoiceNotice(text: "warpnet.voices.nothing-found") }
      }
    }
    .listRowBackground(theme.primaryBackgroundColor)
    .listRowSeparator(.hidden)
    .task(id: query) {
      await search()
    }
  }

  @ViewBuilder
  private func makeSection(_ title: LocalizedStringKey, _ voices: [Voice]) -> some View {
    if !voices.isEmpty {
      Section(title) {
        ForEach(voices, id: \.key) { voice in
          VoiceRow(voice: voice, list: list) {
            AddVoiceButton(voice: voice)
          }
        }
      }
    }
  }

  private func search() async {
    guard !query.isEmpty else {
      near = []
      network = []
      progress = .idle
      return
    }
    let isLongEnough = query.filter { $0.isLetter || $0.isNumber }.count >= Self.minLetters
    progress = isLongEnough ? .asking : .short
    do {
      try await Task.sleep(for: .milliseconds(150))
      _ = try await find(isNetwork: false)
      guard isLongEnough else { return }
      try await Task.sleep(for: .milliseconds(250))
      while try await find(isNetwork: true) {
        progress = .limited
        try await Task.sleep(for: .seconds(6))
      }
      progress = .done
    } catch {
      if !Task.isCancelled { progress = .failed(error.voiceText(or: "warpnet.voices.error.search")) }
    }
  }

  private func find(isNetwork: Bool) async throws -> Bool {
    guard let found = try await client.voices?.search(query, isNetwork: isNetwork) else { return false }
    try Task.checkCancellation()
    near = found.near
    network = found.network
    VoicePlayer.shared.relist(list)
    return found.isLimited
  }
}
