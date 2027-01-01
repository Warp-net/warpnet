import WarpnetTransport

public enum VoiceError: Error, Equatable {
  case tooLarge
  case damaged
}

public enum VoiceFailure: Equatable, Sendable {
  case tooLarge
  case noNode
  case explained(String)
  case unknown

  private static let nodeTexts: [String: String] = [
    "voices: already added": "This voice message is already in your voices",
    "voices: less than 1 GB of free disk space is left": "Less than 1 GB of free disk space is left, the voice message was not added",
    "voices: audio is too large: 36 MB is the maximum": "The voice message is too large: 36 MB is the maximum",
    "voices: not an mp3 file": "Only mp3 files can be added",
    "voices: empty title": "The voice message needs a title",
    "voices: empty album name": "The album needs a name",
    "voices: search query is too long": "The search text is too long",
    "not available in the demo": "Not available in the demo",
  ]

  public init(_ error: Error) {
    switch error {
    case VoiceError.tooLarge:
      self = .tooLarge
    case WarpnetError.notConnected, WarpnetError.notInitialised, WarpnetError.transportFailure:
      self = .noNode
    case let WarpnetError.protocolError(_, message):
      self = Self.nodeTexts[message].map(Self.explained) ?? .unknown
    default:
      self = .unknown
    }
  }
}

extension Error {
  func isFromNode(_ text: String) -> Bool {
    guard case let .protocolError(_, message) = self as? WarpnetError else { return false }
    return message == text
  }
}
