import DesignSystem
import Env
import Models
import Network
import SwiftUI

@MainActor
public struct AttachVoicesView: View {
  @Environment(\.dismiss) private var dismiss
  @Environment(Client.self) private var client
  @Environment(Theme.self) private var theme

  @State private var own: [Voice] = []
  @State private var isLoading = true
  @State private var isUploading = false
  @State private var failure: String?
  @State private var chosen: [Voice]

  @Binding private var voices: [Voice]

  public init(voices: Binding<[Voice]>) {
    _voices = voices
    _chosen = .init(initialValue: voices.wrappedValue)
  }

  private var isFull: Bool {
    chosen.count >= VoicesRepository.maxAttached
  }

  private var shown: [Voice] {
    own.filter { !$0.isCopying }
  }

  public var body: some View {
    NavigationStack {
      Form {
        Section {
          HStack {
            Text("warpnet.voices.chosen-\(chosen.count)-\(VoicesRepository.maxAttached)")
              .foregroundStyle(.secondary)
            Spacer()
            Button("warpnet.voices.upload") { isUploading = true }
              .buttonStyle(.bordered)
              .disabled(isFull)
          }
        }
        .listRowBackground(theme.primaryBackgroundColor)
        Section {
          ForEach(shown, id: \.key) { voice in
            makeRow(voice)
          }
          if let failure {
            Text(failure)
          } else if isLoading {
            ProgressView()
              .frame(maxWidth: .infinity)
          } else if shown.isEmpty {
            Text("warpnet.voices.empty")
              .foregroundStyle(.secondary)
          }
        }
        .listRowBackground(theme.primaryBackgroundColor)
      }
      .scrollContentBackground(.hidden)
      .background(theme.secondaryBackgroundColor)
      .navigationTitle("warpnet.voices.attach")
      .navigationBarTitleDisplayMode(.inline)
      .toolbar {
        ToolbarItem(placement: .cancellationAction) {
          Button("action.cancel") { dismiss() }
        }
        ToolbarItem(placement: .confirmationAction) {
          Button("warpnet.voices.attach.done") {
            voices = chosen
            dismiss()
          }
        }
      }
      .voiceUpload(isPresented: $isUploading) { voice in
        own = [voice].adding(own)
        if !voice.isCopying, !isFull { chosen = chosen.adding([voice]) }
      }
    }
    .task {
      await load()
    }
  }

  private func makeRow(_ voice: Voice) -> some View {
    let isChosen = chosen.contains { $0.key == voice.key }
    return Button {
      if isChosen {
        chosen.removeAll { $0.key == voice.key }
      } else {
        chosen.append(voice)
      }
    } label: {
      HStack {
        Image(systemName: isChosen ? "checkmark.circle.fill" : "circle")
          .foregroundStyle(isChosen ? theme.tintColor : .secondary)
        VoiceName(voice: voice, note: voice.speaker)
        Spacer()
        VoiceTime(milliseconds: voice.durationMs)
      }
      .contentShape(Rectangle())
    }
    .buttonStyle(.plain)
    .disabled(!isChosen && isFull)
    .accessibilityAddTraits(isChosen ? .isSelected : [])
  }

  private func load() async {
    defer { isLoading = false }
    guard let node = client.voices, let ownId = CurrentAccount.shared.account?.id else { return }
    var offset = 0
    var hasMore = true
    do {
      while hasMore {
        let page = try await node.voices(of: ownId, from: offset)
        offset += page.voices.count
        own = own.adding(page.voices)
        hasMore = page.hasMore && !page.voices.isEmpty
      }
    } catch {
      if !Task.isCancelled { failure = error.voiceText(or: "warpnet.voices.error.load") }
    }
  }
}
