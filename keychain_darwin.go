package main

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <stdlib.h>
#include <Security/Security.h>

static OSStatus honkKeychainSave(const char *service, const char *account, const void *data, int n) {
	CFStringRef svc = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef acc = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	CFDataRef val = CFDataCreate(NULL, data, n);
	const void *keys[] = {kSecClass, kSecAttrService, kSecAttrAccount};
	const void *vals[] = {kSecClassGenericPassword, svc, acc};
	CFDictionaryRef query = CFDictionaryCreate(NULL, keys, vals, 3, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	const void *ukeys[] = {kSecValueData};
	const void *uvals[] = {val};
	CFDictionaryRef update = CFDictionaryCreate(NULL, ukeys, uvals, 1, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	OSStatus st = SecItemUpdate(query, update);
	if (st == errSecItemNotFound) {
		const void *akeys[] = {kSecClass, kSecAttrService, kSecAttrAccount, kSecValueData};
		const void *avals[] = {kSecClassGenericPassword, svc, acc, val};
		CFDictionaryRef add = CFDictionaryCreate(NULL, akeys, avals, 4, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
		st = SecItemAdd(add, NULL);
		CFRelease(add);
	}
	CFRelease(update);
	CFRelease(query);
	CFRelease(val);
	CFRelease(acc);
	CFRelease(svc);
	return st;
}

static OSStatus honkKeychainLoad(const char *service, const char *account, void **out, int *n) {
	CFStringRef svc = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef acc = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	const void *keys[] = {kSecClass, kSecAttrService, kSecAttrAccount, kSecReturnData, kSecMatchLimit};
	const void *vals[] = {kSecClassGenericPassword, svc, acc, kCFBooleanTrue, kSecMatchLimitOne};
	CFDictionaryRef query = CFDictionaryCreate(NULL, keys, vals, 5, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFTypeRef res = NULL;
	OSStatus st = SecItemCopyMatching(query, &res);
	if (st == errSecSuccess) {
		CFDataRef d = (CFDataRef)res;
		*n = (int)CFDataGetLength(d);
		*out = malloc(*n > 0 ? *n : 1);
		CFDataGetBytes(d, CFRangeMake(0, *n), *out);
		CFRelease(res);
	}
	CFRelease(query);
	CFRelease(acc);
	CFRelease(svc);
	return st;
}

static OSStatus honkKeychainDelete(const char *service, const char *account) {
	CFStringRef svc = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef acc = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	const void *keys[] = {kSecClass, kSecAttrService, kSecAttrAccount};
	const void *vals[] = {kSecClassGenericPassword, svc, acc};
	CFDictionaryRef query = CFDictionaryCreate(NULL, keys, vals, 3, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	OSStatus st = SecItemDelete(query);
	CFRelease(query);
	CFRelease(acc);
	CFRelease(svc);
	return st;
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// keychain keeps the creds as a generic password in the login keychain.
// The bytes go through the Security framework, never through a command line.
type keychain struct{ service, account string }

func newCredStore() credStore { return keychain{keychainService, keychainAccount} }

func (k keychain) names() (svc, acc *C.char) {
	return C.CString(k.service), C.CString(k.account)
}

func (k keychain) Load() ([]byte, error) {
	svc, acc := k.names()
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acc))
	var out unsafe.Pointer
	var n C.int
	st := C.honkKeychainLoad(svc, acc, &out, &n)
	switch st {
	case C.errSecSuccess:
		defer C.free(out)
		return C.GoBytes(out, n), nil
	case C.errSecItemNotFound:
		return nil, errNoCreds
	}
	return nil, fmt.Errorf("read the keychain: status %d", int(st))
}

func (k keychain) Save(creds []byte) error {
	svc, acc := k.names()
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acc))
	var p unsafe.Pointer
	if len(creds) > 0 {
		p = unsafe.Pointer(&creds[0])
	}
	if st := C.honkKeychainSave(svc, acc, p, C.int(len(creds))); st != C.errSecSuccess {
		return fmt.Errorf("write the keychain: status %d", int(st))
	}
	return nil
}

func (k keychain) Delete() error {
	svc, acc := k.names()
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acc))
	st := C.honkKeychainDelete(svc, acc)
	if st != C.errSecSuccess && st != C.errSecItemNotFound {
		return fmt.Errorf("delete from the keychain: status %d", int(st))
	}
	return nil
}
