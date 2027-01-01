import DesignSystem
import Env
import Models
import Network
import SwiftUI

extension Swift.Duration {
  var voiceTime: String {
    self < .seconds(3600)
      ? formatted(.time(pattern: .minuteSecond(padMinuteToLength: 1, roundFractionalSeconds: .down)))
      : formatted(.time(pattern: .hourMinuteSecond(padHourToLength: 1, roundFractionalSeconds: .down)))
  }
}

@MainActor
struct VoiceButton: View {
  @Environment(Theme.self) private var theme

  let icon: String
  let label: LocalizedStringKey
  var isActive = false
  let action: () -> Void

  var body: some View {
    Button(action: action) {
      Image(systemName: icon)
        .frame(width: 36, height: 36)
        .contentShape(Rectangle())
    }
    .buttonStyle(.borderless)
    .foregroundStyle(isActive ? theme.tintColor : .secondary)
    .accessibilityLabel(label)
    .accessibilityAddTraits(isActive ? .isSelected : [])
  }
}

@MainActor
struct PlayButton: View {
  @Environment(Theme.self) private var theme

  let voice: Voice
  let action: () -> Void

  var body: some View {
    let player = VoicePlayer.shared
    let isCurrent = player.voice?.key == voice.key
    let isPlaying = isCurrent && player.isPlaying
    Button(action: action) {
      Group {
        if isCurrent, player.isLoading {
          ProgressView()
        } else {
          Image(systemName: isPlaying ? "pause.fill" : "play.fill")
        }
      }
      .frame(width: 36, height: 36)
      .contentShape(Rectangle())
    }
    .buttonStyle(.borderless)
    .foregroundStyle(theme.tintColor)
    .accessibilityLabel(isPlaying ? "warpnet.voices.pause" : "warpnet.voices.play-\(voice.name)")
  }
}

@MainActor
struct VoiceTime: View {
  let milliseconds: Int64

  var body: some View {
    Text(Swift.Duration.milliseconds(milliseconds).voiceTime)
      .font(.scaledFootnote.monospacedDigit())
      .foregroundStyle(.secondary)
  }
}

@MainActor
struct VoiceName: View {
  @Environment(Theme.self) private var theme

  let voice: Voice
  let note: String

  var body: some View {
    VStack(alignment: .leading, spacing: 0) {
      Text(voice.title)
        .font(.scaledSubheadline.weight(.medium))
        .foregroundStyle(theme.labelColor)
      if !note.isEmpty {
        Text(note)
          .font(.scaledFootnote)
          .foregroundStyle(.secondary)
      }
      if voice.holders > 1 {
        Text("warpnet.voices.holders \(voice.holders)")
          .font(.scaledFootnote)
          .foregroundStyle(.secondary)
      }
    }
    .lineLimit(1)
  }
}

@MainActor
struct UserName: View {
  @Environment(Client.self) private var client

  let userId: String
  let text: (String) -> LocalizedStringKey

  @State private var name = "…"

  var body: some View {
    Text(text(name))
      .task(id: userId) {
        name = await (try? client.voices?.userName(userId)) ?? String(localized: "warpnet.voices.owner")
      }
  }
}

@MainActor
struct VoiceProgress: View {
  let voice: Voice

  @State private var dragged: Double?

  var body: some View {
    let player = VoicePlayer.shared
    let duration = max(1, Double(voice.durationMs) / 1000)
    TimelineView(.animation(minimumInterval: 0.5, paused: !player.isPlaying)) { _ in
      let position = min(duration, dragged ?? player.position)
      HStack(spacing: 8) {
        Slider(value: Binding(get: { min(duration, dragged ?? player.position) }, set: { dragged = $0 }), in: 0 ... duration) { isEditing in
          guard !isEditing, let target = dragged else { return }
          player.seek(to: target)
          dragged = nil
        }
        .accessibilityLabel("warpnet.voices.position")
        .accessibilityValue(Swift.Duration.seconds(position).voiceTime)
        Text(verbatim: "\(Swift.Duration.seconds(position).voiceTime) / \(Swift.Duration.seconds(duration).voiceTime)")
          .font(.scaledFootnote.monospacedDigit())
          .foregroundStyle(.secondary)
      }
    }
  }
}

@MainActor
struct AddVoiceButton: View {
  let voice: Voice

  var body: some View {
    let copier = VoiceCopier.shared
    if voice.userId != CurrentAccount.shared.account?.id {
      CopyMark(state: copier.state(of: voice), ownerId: voice.userId) { copier.add(voice) }
        .onAppear { copier.resume(voice) }
    }
  }
}

@MainActor
struct CopyMark: View {
  let state: VoiceCopier.State
  let ownerId: String
  var onAdd: () -> Void = {}

  var body: some View {
    switch state {
    case .none:
      VoiceButton(icon: "plus", label: "warpnet.voices.add", action: onAdd)
    case .added:
      VoiceButton(icon: "checkmark", label: "warpnet.voices.is-added") {}
        .disabled(true)
    case .copying:
      ProgressView()
        .frame(width: 36, height: 36)
        .accessibilityLabel("warpnet.voices.copying")
    case .waiting:
      UserName(userId: ownerId) { "warpnet.voices.waiting-\($0)" }
        .font(.scaledFootnote)
        .foregroundStyle(.secondary)
        .frame(maxWidth: 110)
    }
  }
}

@MainActor
struct VoiceRow<Actions: View>: View {
  private let voice: Voice
  private let list: () -> VoiceList
  private let note: String
  private let isSeekable: Bool
  private let actions: Actions

  init(voice: Voice,
       list: @autoclosure @escaping () -> VoiceList,
       note: String? = nil,
       isSeekable: Bool = false,
       @ViewBuilder actions: () -> Actions)
  {
    self.voice = voice
    self.list = list
    self.note = note ?? voice.speaker
    self.isSeekable = isSeekable
    self.actions = actions()
  }

  var body: some View {
    let player = VoicePlayer.shared
    VStack(spacing: 0) {
      HStack(spacing: 4) {
        PlayButton(voice: voice) {
          player.play(voice, from: list())
        }
        VoiceName(voice: voice, note: note)
          .frame(maxWidth: .infinity, alignment: .leading)
        actions
        VoiceTime(milliseconds: voice.durationMs)
      }
      if isSeekable, player.voice?.key == voice.key {
        VoiceProgress(voice: voice)
          .padding(.horizontal, 8)
      }
    }
  }
}

@MainActor
public struct VoicePanel: View {
  @Environment(Theme.self) private var theme

  @State private var isOpen = false

  public init() {}

  public var body: some View {
    let player = VoicePlayer.shared
    if let voice = player.voice {
      VStack(spacing: 4) {
        HStack(spacing: 4) {
          PlayButton(voice: voice) { player.toggle() }
          Button {
            isOpen.toggle()
          } label: {
            VoiceName(voice: voice, note: voice.speaker)
              .frame(maxWidth: .infinity, alignment: .leading)
              .contentShape(Rectangle())
          }
          .buttonStyle(.plain)
          .accessibilityHint(isOpen ? "warpnet.voices.player.less" : "warpnet.voices.player.more")
          AddVoiceButton(voice: voice)
          VoiceButton(icon: "xmark", label: "warpnet.voices.close-player") { player.stop() }
        }
        if isOpen {
          VoiceProgress(voice: voice)
          controls
        }
      }
      .padding(.horizontal, 12)
      .padding(.vertical, 6)
      .background(theme.secondaryBackgroundColor)
    }
  }

  private var controls: some View {
    let player = VoicePlayer.shared
    return HStack {
      VoiceButton(icon: "shuffle", label: "warpnet.voices.shuffle", isActive: player.isShuffled) {
        player.toggleShuffle()
      }
      Spacer()
      VoiceButton(icon: "backward.fill", label: "warpnet.voices.previous") { player.previous() }
      Spacer()
      VoiceButton(icon: "forward.fill", label: "warpnet.voices.next") { player.next() }
      Spacer()
      repeatButton
      Spacer()
      VoiceButton(icon: "dot.radiowaves.left.and.right",
                  label: player.isShared ? "warpnet.voices.shared" : "warpnet.voices.share",
                  isActive: player.isShared)
      {
        player.toggleShared()
      }
    }
  }

  private var repeatButton: some View {
    let player = VoicePlayer.shared
    let label: LocalizedStringKey = switch player.repeatMode {
    case .off: "warpnet.voices.repeat-off"
    case .all: "warpnet.voices.repeat-all"
    case .one: "warpnet.voices.repeat-one"
    }
    return VoiceButton(icon: player.repeatMode == .one ? "repeat.1" : "repeat",
                       label: label,
                       isActive: player.repeatMode != .off)
    {
      player.toggleRepeat()
    }
  }
}

@MainActor
public struct AttachedVoicesView: View {
  @Environment(Client.self) private var client

  @State private var deleted: Set<String> = []

  private let voices: [Voice]
  private let listId: String

  public init(voices: [Voice], listId: String) {
    self.voices = voices
    self.listId = listId
  }

  public var body: some View {
    VStack(alignment: .leading, spacing: 4) {
      ForEach(voices, id: \.key) { voice in
        if deleted.contains(voice.key) {
          Text("warpnet.voices.deleted")
            .font(.scaledFootnote)
            .foregroundStyle(.secondary)
        } else {
          VoiceRow(voice: voice,
                   list: VoiceList(id: listId, voices: voices.filter { !deleted.contains($0.key) }),
                   isSeekable: true)
          {
            AddVoiceButton(voice: voice)
          }
        }
      }
    }
    .task(id: listId) {
      for voice in voices where await client.voices?.isDeleted(voice) == true {
        deleted.insert(voice.key)
      }
    }
  }
}

@MainActor
public struct ChosenVoicesView: View {
  @Binding private var voices: [Voice]

  public init(voices: Binding<[Voice]>) {
    _voices = voices
  }

  public var body: some View {
    VStack(spacing: 4) {
      ForEach(voices, id: \.key) { voice in
        HStack(spacing: 8) {
          Image(systemName: "waveform")
            .foregroundStyle(.secondary)
            .accessibilityHidden(true)
          VoiceName(voice: voice, note: voice.speaker)
            .frame(maxWidth: .infinity, alignment: .leading)
          VoiceButton(icon: "xmark", label: "warpnet.voices.remove-\(voice.name)") {
            voices.removeAll { $0.key == voice.key }
          }
        }
      }
    }
  }
}

@MainActor
public struct VoiceStatusLine: View {
  @Environment(Client.self) private var client

  @State private var voice: Voice?

  private let userId: String

  public init(userId: String) {
    self.userId = userId
  }

  public var body: some View {
    VStack(alignment: .leading, spacing: 4) {
      if let voice {
        Text("warpnet.voices.listening-now")
          .font(.scaledFootnote)
          .foregroundStyle(.secondary)
        VoiceRow(voice: voice, list: VoiceList(id: "status-\(userId)", voices: [voice])) {
          AddVoiceButton(voice: voice)
        }
      }
    }
    .task(id: userId) {
      while !Task.isCancelled {
        if let node = client.voices {
          do { voice = try await node.status(of: userId) } catch {} // the node is away: keep the last known status
        }
        try? await Task.sleep(for: .seconds(30))
      }
    }
  }
}
