//go:build darwin && cgo

package smsmail

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <stdlib.h>
#include <string.h>

// Keep Core Foundation objects on the C side of the cgo boundary.
static CFMutableDictionaryRef mailQuery(const char *id) {
    CFStringRef account = CFStringCreateWithCString(NULL, id, kCFStringEncodingUTF8);
    if (!account) return NULL;
    CFMutableDictionaryRef query = CFDictionaryCreateMutable(NULL, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (query) {
        CFDictionarySetValue(query, kSecClass, kSecClassGenericPassword);
        CFDictionarySetValue(query, kSecAttrService, CFSTR("com.djonehub.native.sms-mail"));
        CFDictionarySetValue(query, kSecAttrAccount, account);
    }
    CFRelease(account);
    return query;
}

static OSStatus saveMailSecret(const char *id, const void *secret, size_t length) {
    CFMutableDictionaryRef query = mailQuery(id);
    if (!query) return errSecAllocate;
    CFDataRef data = CFDataCreate(NULL, secret, (CFIndex)length);
    if (!data) { CFRelease(query); return errSecAllocate; }
    CFDictionarySetValue(query, kSecAttrLabel, CFSTR("DJOneHub SMTP"));
    CFDictionarySetValue(query, kSecValueData, data);
    OSStatus status = SecItemAdd(query, NULL);
    CFRelease(data);
    CFRelease(query);
    return status;
}

static OSStatus readMailSecret(const char *id, void **copy, int *length) {
    CFMutableDictionaryRef query = mailQuery(id);
    if (!query) return errSecAllocate;
    CFDictionarySetValue(query, kSecMatchLimit, kSecMatchLimitOne);
    CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
    CFTypeRef result = NULL;
    OSStatus status = SecItemCopyMatching(query, &result);
    CFRelease(query);
    if (status != errSecSuccess) return status;
    if (!result || CFGetTypeID(result) != CFDataGetTypeID()) {
        if (result) CFRelease(result);
        return errSecDecode;
    }
    CFDataRef data = (CFDataRef)result;
    CFIndex size = CFDataGetLength(data);
    if (size <= 0 || size > 16384) { CFRelease(result); return errSecDecode; }
    *copy = malloc((size_t)size);
    if (*copy) { memcpy(*copy, CFDataGetBytePtr(data), (size_t)size); *length = (int)size; }
    CFRelease(result);
    return *copy ? errSecSuccess : errSecAllocate;
}

static void deleteMailSecret(const char *id) {
    CFMutableDictionaryRef query = mailQuery(id);
    if (query) { SecItemDelete(query); CFRelease(query); }
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

type keychain struct{}

func (keychain) put(id, password string) error {
	account, secret := C.CString(id), C.CBytes([]byte(password))
	defer C.free(unsafe.Pointer(account))
	defer C.free(secret)
	if C.saveMailSecret(account, secret, C.size_t(len(password))) != C.errSecSuccess {
		return errors.New("无法将 SMTP 授权码保存到登录钥匙串")
	}
	return nil
}

func (keychain) get(id string) (string, error) {
	account := C.CString(id)
	defer C.free(unsafe.Pointer(account))
	var data unsafe.Pointer
	var size C.int
	if C.readMailSecret(account, &data, &size) != C.errSecSuccess {
		return "", errors.New("无法读取 SMTP 授权码，请解锁登录钥匙串或重新保存授权码")
	}
	defer C.free(data)
	return C.GoStringN((*C.char)(data), size), nil
}

func (keychain) remove(id string) {
	account := C.CString(id)
	defer C.free(unsafe.Pointer(account))
	C.deleteMailSecret(account)
}
