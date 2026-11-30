// photos-import: adds files to Photos as Hidden items.
// Usage: photos-import <manifest.json>, where the manifest is [{"path": "...", "video": false}].
// Prints a JSON array of the new assets' local identifiers, in manifest order.
import Foundation
import Photos

struct Item: Decodable { let path: String; let video: Bool }

func fail(_ s: String) -> Never {
  FileHandle.standardError.write((s + "\n").data(using: .utf8)!)
  exit(1)
}

func run() {
  guard CommandLine.arguments.count == 2 else { fail("usage: photos-import <manifest.json>") }
  var status = PHPhotoLibrary.authorizationStatus(for: .readWrite)
  if status == .notDetermined {
    let sem = DispatchSemaphore(value: 0)
    PHPhotoLibrary.requestAuthorization(for: .readWrite) { s in status = s; sem.signal() }
    sem.wait()
  }
  // .limited is enough: an app can always add new assets.
  guard status == .authorized || status == .limited else {
    fail("no Photos access (status \(status.rawValue)). Allow it in System Settings › Privacy & Security › Photos for the app that runs refs")
  }
  do {
    let items = try JSONDecoder().decode([Item].self, from: Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[1])))
    var ids: [String] = []
    try PHPhotoLibrary.shared().performChangesAndWait {
      for item in items {
        let req = PHAssetCreationRequest.forAsset()
        let opts = PHAssetResourceCreationOptions()
        opts.originalFilename = (item.path as NSString).lastPathComponent
        req.addResource(with: item.video ? .video : .photo, fileURL: URL(fileURLWithPath: item.path), options: opts)
        req.isHidden = true
        ids.append(req.placeholderForCreatedAsset?.localIdentifier ?? "")
      }
    }
    print(String(data: try JSONEncoder().encode(ids), encoding: .utf8)!)
  } catch {
    fail("import failed: \(error)")
  }
}

DispatchQueue.global().async { run(); exit(0) }
dispatchMain()
