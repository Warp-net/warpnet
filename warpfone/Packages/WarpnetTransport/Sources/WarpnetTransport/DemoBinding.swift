import Foundation

/// Wraps the node binding with the demo mode: pairing with the `demo`
/// network answers every request from a `DemoNode` in memory instead of
/// starting the node, so the demo never touches the network.
public final class DemoBinding: WarpnetBinding, @unchecked Sendable {
  public static let network = "demo"
  public static let authNodeInfo = AuthNodeInfo(
    token: "demo",
    psk: "",
    network: network,
    addresses: ["/dns4/demo/tcp/4001"],
    nodeId: DemoNode.nodeId,
    userId: DemoNode.ownerId,
    bootstrapPeers: []
  )

  private let node: WarpnetBinding
  private let lock = NSLock()
  private var demo: DemoNode?

  public init(node: WarpnetBinding) {
    self.node = node
  }

  private var current: DemoNode? {
    lock.lock()
    defer { lock.unlock() }
    return demo
  }

  public func initialize(privKeyHex: String, warpNetwork: String, pskHex: String, bootstrapNodes: String) -> String {
    guard warpNetwork == Self.network else {
      return node.initialize(privKeyHex: privKeyHex, warpNetwork: warpNetwork, pskHex: pskHex, bootstrapNodes: bootstrapNodes)
    }
    lock.lock()
    defer { lock.unlock() }
    if demo != nil {
      return "already initialized"
    }
    demo = DemoNode()
    return ""
  }

  public func connect(addrInfo: String) -> String {
    current == nil ? node.connect(addrInfo: addrInfo) : ""
  }

  public func stream(protocolId: String, data: String) -> String {
    guard let demo = current else { return node.stream(protocolId: protocolId, data: data) }
    return demo.handle(protocolId: protocolId, envelope: data)
  }

  public func streamBytes(protocolId: String, data: String) -> Data {
    guard let demo = current else { return node.streamBytes(protocolId: protocolId, data: data) }
    return Data(demo.handle(protocolId: protocolId, envelope: data).utf8)
  }

  public func peerId() -> String {
    current == nil ? node.peerId() : "12D3KooWDemoDevice"
  }

  public func isConnected() -> Bool {
    current == nil ? node.isConnected() : true
  }

  public func connectedness() -> String {
    current == nil ? node.connectedness() : "Connected"
  }

  public func disconnect() -> String {
    current == nil ? node.disconnect() : ""
  }

  public func pause() {
    if current == nil { node.pause() }
  }

  public func resume() {
    if current == nil { node.resume() }
  }

  public func shutdown() -> String {
    lock.lock()
    let wasDemo = demo != nil
    demo = nil
    lock.unlock()
    return wasDemo ? "" : node.shutdown()
  }

  public func sign(body: String) -> String {
    current == nil ? node.sign(body: body) : "ZGVtbw=="
  }

  public func refreshPeerAddrs(_ addrs: String) -> String {
    current == nil ? node.refreshPeerAddrs(addrs) : ""
  }

  public func setLogSink(_ sink: NodeLogSink?) {
    node.setLogSink(sink)
  }

  public func setLogSinkMinLevel(_ level: NodeLogLevel) {
    node.setLogSinkMinLevel(level)
  }
}
