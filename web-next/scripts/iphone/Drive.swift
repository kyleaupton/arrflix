import XCTest

// Runs the commands iphone.mjs leaves in in/N.json, in order, and answers in out/N.json.
// It is a UI test because that is the only supported way to touch a simulated phone.
final class Drive: XCTestCase {
  let root = "/tmp/arrflix-iphone"
  // Never busy, so coordinates go through it: the app under test rarely looks idle.
  let board = XCUIApplication(bundleIdentifier: "com.apple.springboard")
  var app = XCUIApplication(bundleIdentifier: "com.apple.springboard")

  // A failed lookup is an answer, not the end of the run.
  override func record(_ issue: XCTIssue) { NSLog("issue: \(issue.compactDescription)") }

  func testDrive() throws {
    continueAfterFailure = true
    let fm = FileManager.default
    var n = 1
    let idle = { Date().addingTimeInterval(3600) }
    var deadline = idle()
    try? "ready".write(toFile: "\(root)/ready", atomically: true, encoding: .utf8)
    while Date() < deadline {
      let path = "\(root)/in/\(n).json"
      guard let data = fm.contents(atPath: path) else { usleep(100_000); continue }
      let c = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] ?? [:]
      if c["do"] as? String == "quit" { return }
      let out = run(c)
      try? out.write(toFile: "\(root)/out/\(n).tmp", atomically: true, encoding: .utf8)
      try? fm.moveItem(atPath: "\(root)/out/\(n).tmp", toPath: "\(root)/out/\(n).json")
      n += 1
      deadline = idle()
    }
  }

  func point(_ x: Double, _ y: Double) -> XCUICoordinate {
    board.coordinate(withNormalizedOffset: .zero).withOffset(CGVector(dx: x, dy: y))
  }

  func find(_ c: [String: Any]) -> XCUIElement? {
    let text = c["text"] as? String ?? ""
    let exact = NSPredicate(format: "label == %@ OR identifier == %@ OR placeholderValue == %@ OR title == %@", text, text, text, text)
    let part = NSPredicate(format: "label CONTAINS[c] %@", text)
    let wait = c["wait"] as? Double ?? 8
    let end = Date().addingTimeInterval(wait)
    repeat {
      for p in [exact, part] {
        let all = app.descendants(matching: .any).matching(p).allElementsBoundByIndex
        if let i = c["index"] as? Int { if i < all.count { return all[i] } }
        else if let hit = all.last(where: { $0.exists && $0.frame.width > 1 && $0.frame.minY >= 0 && $0.frame.maxY <= 880 }) { return hit }
      }
      usleep(200_000)
    } while Date() < end
    return nil
  }

  func run(_ c: [String: Any]) -> String {
    let x = c["x"] as? Double ?? 0, y = c["y"] as? Double ?? 0
    switch c["do"] as? String ?? "" {
    case "app":
      app = XCUIApplication(bundleIdentifier: c["id"] as! String)
      if c["launch"] as? Bool == true { app.launch() }
      if c["activate"] as? Bool == true { app.activate() }
      return "\(app.state.rawValue)"
    case "terminate": app.terminate()
    case "home": XCUIDevice.shared.press(.home)
    case "rotate": XCUIDevice.shared.orientation = c["to"] as? String == "left" ? .landscapeLeft : .portrait
    case "tap":
      if c["text"] != nil {
        guard let e = find(c) else { return "not found" }
        let f = e.frame; point(f.midX, f.midY).tap(); return "tapped \(e.elementType.rawValue) '\(e.label)' \(f)"
      }
      point(x, y).tap()
    case "hold":
      if c["text"] != nil { guard let e = find(c) else { return "not found" }; point(e.frame.midX, e.frame.midY).press(forDuration: 1.2) }
      else { point(x, y).press(forDuration: 1.2) }
    case "type": app.typeText(c["keys"] as! String)
    case "drag":
      point(x, y).press(forDuration: c["hold"] as? Double ?? 0.05, thenDragTo: point(c["x2"] as! Double, c["y2"] as! Double),
        withVelocity: XCUIGestureVelocity(rawValue: CGFloat(c["speed"] as? Double ?? 600)), thenHoldForDuration: c["end"] as? Double ?? 0)
    case "open": XCUIDevice.shared.system.open(URL(string: c["url"] as! String)!)
    case "find": guard let e = find(c) else { return "not found" }; return "\(e.elementType.rawValue) '\(e.label)' \(e.frame) value=\(String(describing: e.value))"
    case "tree": return app.debugDescription
    default: return "unknown command"
    }
    return "ok"
  }
}
