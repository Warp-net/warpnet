import AVFoundation
import Models
import Network
import UniformTypeIdentifiers

final class VoiceLoader: NSObject, AVAssetResourceLoaderDelegate, @unchecked Sendable {
  private struct Request: @unchecked Sendable {
    let value: AVAssetResourceLoadingRequest
    let data: AVAssetResourceLoadingDataRequest
  }

  private static let retryDelay = Swift.Duration.seconds(2)

  private let voice: Voice
  private let voices: VoicesRepository
  private let queue = DispatchQueue(label: "site.warpnet.warpfone.voice")
  private let lock = NSLock()
  private var tasks: [ObjectIdentifier: Task<Void, Never>] = [:]
  private var hasFailedPart = false

  init(_ voice: Voice, from voices: VoicesRepository) {
    self.voice = voice
    self.voices = voices
  }

  var hasFailed: Bool {
    lock.withLock { hasFailedPart }
  }

  @MainActor
  func makeItem() -> AVPlayerItem {
    let asset = AVURLAsset(url: URL(string: "warpnet-voice://voice/\(voice.audioKey).mp3")!)
    asset.resourceLoader.setDelegate(self, queue: queue)
    return AVPlayerItem(asset: asset)
  }

  func resourceLoader(_: AVAssetResourceLoader,
                      shouldWaitForLoadingOfRequestedResource loadingRequest: AVAssetResourceLoadingRequest) -> Bool
  {
    if let info = loadingRequest.contentInformationRequest {
      info.contentType = UTType.mp3.identifier
      info.contentLength = voice.size
      info.isByteRangeAccessSupported = true
    }
    guard let data = loadingRequest.dataRequest else {
      loadingRequest.finishLoading()
      return true
    }
    let request = Request(value: loadingRequest, data: data)
    lock.withLock {
      tasks[ObjectIdentifier(loadingRequest)] = Task { await respond(to: request) }
    }
    return true
  }

  func resourceLoader(_: AVAssetResourceLoader, didCancel loadingRequest: AVAssetResourceLoadingRequest) {
    let task = lock.withLock { tasks.removeValue(forKey: ObjectIdentifier(loadingRequest)) }
    task?.cancel()
  }

  private func respond(to request: Request) async {
    let data = request.data
    let end = data.requestsAllDataToEndOfResource
      ? voice.size
      : min(voice.size, data.requestedOffset + Int64(data.requestedLength))
    while data.currentOffset < end, !Task.isCancelled {
      let position = data.currentOffset
      let part = SoundPart(at: position, of: voice.size)
      let loaded = try? await voices.sound(of: voice, part)
      if Task.isCancelled { return }
      lock.withLock { hasFailedPart = loaded == nil }
      if let loaded {
        let start = Int(position - part.offset)
        data.respond(with: loaded.subdata(in: start ..< min(loaded.count, start + Int(end - position))))
      } else {
        try? await Task.sleep(for: Self.retryDelay)
      }
    }
    guard !Task.isCancelled else { return }
    request.value.finishLoading()
    lock.withLock { tasks[ObjectIdentifier(request.value)] = nil }
  }
}
