// Throwaway trial: a Secure Enclave P-256 key through CryptoKit, callable from C.
import CryptoKit
import Foundation
import Security

private func put(_ d: Data, _ out: UnsafeMutablePointer<UInt8>, _ cap: Int32) -> Int32 {
  if d.count > Int(cap) { return -1 }
  d.copyBytes(to: out, count: d.count)
  return Int32(d.count)
}

private func fail(_ what: String) -> Int32 {
  FileHandle.standardError.write("sekey: \(what)\n".data(using: .utf8)!)
  return -1
}

private func load(_ blob: UnsafePointer<UInt8>, _ n: Int32) throws -> SecureEnclave.P256.Signing.PrivateKey {
  try SecureEnclave.P256.Signing.PrivateKey(dataRepresentation: Data(bytes: blob, count: Int(n)))
}

@_cdecl("sekey_create")
public func sekeyCreate(_ out: UnsafeMutablePointer<UInt8>, _ cap: Int32) -> Int32 {
  if !SecureEnclave.isAvailable { return fail("this computer has no Secure Enclave") }
  var error: Unmanaged<CFError>?
  // After first unlock, so that a background runner can sign while the screen is locked.
  guard let access = SecAccessControlCreateWithFlags(
    nil, kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly, .privateKeyUsage, &error)
  else { return fail("access control: \(String(describing: error))") }
  do {
    return put(try SecureEnclave.P256.Signing.PrivateKey(accessControl: access).dataRepresentation, out, cap)
  } catch { return fail("create: \(error)") }
}

@_cdecl("sekey_public")
public func sekeyPublic(_ blob: UnsafePointer<UInt8>, _ n: Int32, _ out: UnsafeMutablePointer<UInt8>, _ cap: Int32) -> Int32 {
  do { return put(try load(blob, n).publicKey.derRepresentation, out, cap) } catch { return fail("load: \(error)") }
}

// Signs the SHA-256 of the message, which CryptoKit computes itself.
@_cdecl("sekey_sign")
public func sekeySign(_ blob: UnsafePointer<UInt8>, _ n: Int32, _ msg: UnsafePointer<UInt8>, _ msgLen: Int32,
                      _ out: UnsafeMutablePointer<UInt8>, _ cap: Int32) -> Int32 {
  do {
    let signature = try load(blob, n).signature(for: Data(bytes: msg, count: Int(msgLen)))
    return put(signature.derRepresentation, out, cap)
  } catch { return fail("sign: \(error)") }
}
