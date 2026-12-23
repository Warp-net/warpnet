import XCTest

final class SimulatorTests: XCTestCase {
  private let app = XCUIApplication(bundleIdentifier: "com.example.warpfone")
  private let springboard = XCUIApplication(bundleIdentifier: "com.apple.springboard")
  private let environment = ProcessInfo.processInfo.environment

  private var demoButton: XCUIElement { app.buttons["Try the demo: no node, no network"] }
  private var timelineTab: XCUIElement { app.tabBars.buttons["Timeline"] }

  override func setUp() {
    continueAfterFailure = false
  }

  override func tearDown() {
    if let run = testRun, run.failureCount > 0 {
      shot("failure")
      print(app.debugDescription)
    }
  }

  func testDemoWorks() {
    app.launch()
    startDemo()
    settle("Welcome to Warpnet")
    shot("timeline")

    app.buttons["Compose"].firstMatch.tap()
    let editor = app.textViews.firstMatch
    XCTAssertTrue(wait(30) { editor.exists })
    editor.tap()
    editor.typeText("Demo tweet zebra")
    let bar = app.navigationBars.containing(.staticText, identifier: "New Tweet").firstMatch
    let post = (bar.exists ? bar : app.navigationBars.firstMatch).buttons.allElementsBoundByIndex.max { $0.frame.maxX < $1.frame.maxX }
    XCTAssertNotNil(post)
    post?.tap()
    XCTAssertTrue(wait(30) { !editor.exists })
    settle("Demo tweet zebra")
    shot("tweet")

    app.tabBars.buttons["Notifications"].tap()
    settle("alice")
    shot("notifications")

    app.tabBars.buttons["Messages"].tap()
    settle("Send me a message")
    shot("chats")
    let row = text("Send me a message")
    if row.exists {
      row.tap()
    } else {
      app.cells.firstMatch.tap()
    }
    let field = app.descendants(matching: .any).matching(NSPredicate(format: "placeholderValue == 'New Message' OR value BEGINSWITH 'Hello from'")).firstMatch
    XCTAssertTrue(wait(30) { field.exists })
    field.tap()
    field.typeText("Hello from the simulator")
    XCTAssertTrue(wait(10) { self.sendButton(beside: field) != nil })
    sendButton(beside: field)?.tap()
    settle("Got it!")
    shot("chat")
  }

  func testDemoIsNotRemembered() {
    app.launch()
    XCTAssertTrue(wait(60) { self.demoButton.exists })
    XCTAssertFalse(timelineTab.exists)
    shot("screen")
  }

  func testPair() {
    app.launch()
    let manual = app.buttons["Enter pairing data manually"]
    reveal(manual)
    manual.tap()
    let submit = app.buttons["Pair"]
    XCTAssertTrue(wait(30) { submit.exists })
    let paste = app.buttons["Paste"]
    if wait(10, { paste.exists }) {
      paste.tap()
    }
    XCTAssertTrue(wait(20) { submit.isEnabled }, "the pasted data did not reach the field")
    submit.tap()

    let toggle = app.switches["I agree"]
    reveal(toggle)
    shot("confirmation")
    toggle.coordinate(withNormalizedOffset: CGVector(dx: 0.93, dy: 0.5)).tap()
    let connect = app.buttons["Connect"]
    reveal(connect)
    if !connect.isEnabled {
      toggle.switches.firstMatch.tap()
    }
    XCTAssertTrue(wait(10) { connect.isEnabled })
    connect.tap()
    assertPaired()
  }

  func testOpensPaired() {
    app.launch()
    assertPaired()
  }

  func testWaitsForTheNodeAndOpens() {
    app.launch()
    assertWaiting()
    shot("waiting")
    signal()
    assertPaired()
  }

  func testStaysPairedInForeground() {
    app.launch()
    assertPaired()
    signal()
    XCTAssertFalse(wait(60) { self.demoButton.exists }, "the app fell back to the pairing screen")
    app.terminate()
  }

  func testDemoWhileTheNodeIsDown() {
    app.launch()
    assertWaiting()
    app.buttons["Scan a new code"].tap()
    startDemo()
    settle("Welcome to Warpnet")
    shot("timeline")
    app.terminate()
  }

  func testRemovedWhileOpen() {
    app.launch()
    assertPaired()
    signal()
    assertReset()
  }

  func testRemovedWhileClosed() {
    app.launch()
    assertReset()
  }

  private func startDemo() {
    reveal(demoButton)
    demoButton.tap()
    XCTAssertTrue(wait(60) { self.timelineTab.exists }, "the demo did not open")
  }

  private func assertPaired() {
    XCTAssertTrue(wait(240) { self.timelineTab.exists || self.demoButton.exists }, "the app neither opened nor gave up")
    XCTAssertTrue(timelineTab.exists, "the app shows the pairing screen instead of opening paired")
    settle(environment["MARKER"] ?? "")
    shot("paired")
    XCTAssertTrue(timelineTab.exists)
  }

  private func assertReset() {
    XCTAssertTrue(wait(180) { self.demoButton.exists }, "the removed device kept its access")
    shot("screen")
    XCTAssertFalse(timelineTab.exists)
  }

  private func assertWaiting() {
    let isWaiting = { self.text("Could not reach your node").exists }
    XCTAssertTrue(wait(300) { isWaiting() || self.demoButton.exists }, "no waiting screen")
    XCTAssertTrue(isWaiting(), "the app dropped to the pairing screen while the node is down")
  }

  private func text(_ part: String) -> XCUIElement {
    app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", part)).firstMatch
  }

  private func settle(_ part: String) {
    _ = wait(20) { self.text(part).exists }
    Thread.sleep(forTimeInterval: 2)
    answerAlert()
  }

  private func reveal(_ element: XCUIElement) {
    XCTAssertTrue(wait(60) { self.app.staticTexts["Connect to my node"].exists || element.exists })
    for _ in 0 ..< 4 where !(element.exists && element.isHittable) {
      app.swipeUp()
      Thread.sleep(forTimeInterval: 1)
    }
    XCTAssertTrue(wait(10) { element.exists && element.isHittable }, "\(element) is missing")
  }

  private func sendButton(beside field: XCUIElement) -> XCUIElement? {
    app.buttons.allElementsBoundByIndex.first {
      $0.frame.minX >= field.frame.maxX && abs($0.frame.midY - field.frame.midY) < 40
    }
  }

  private func wait(_ timeout: TimeInterval, _ condition: () -> Bool) -> Bool {
    let deadline = Date().addingTimeInterval(timeout)
    repeat {
      answerAlert()
      if condition() { return true }
      Thread.sleep(forTimeInterval: 0.5)
    } while Date() < deadline
    return false
  }

  private func answerAlert() {
    let allow = springboard.alerts.buttons["Allow"]
    guard allow.exists else { return }
    let frame = allow.frame
    allow.tap()
    Thread.sleep(forTimeInterval: 1)
    print("E2E alert: Allow tapped at \(frame), still there after 1 s: \(allow.exists)")
    _ = allow.waitForNonExistence(timeout: 15)
    Thread.sleep(forTimeInterval: 1)
  }

  private func signal() {
    FileManager.default.createFile(atPath: "\(environment["OUT"]!)/signal", contents: nil)
  }

  private func shot(_ name: String) {
    let path = "\(environment["OUT"]!)/\(environment["STEP"]!)-\(name).png"
    try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: path))
  }
}
