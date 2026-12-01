//go:build darwin && cgo

package smsmail

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <stdlib.h>
#include <string.h>

static void deleteMailPassword(const char *service, const char *account) {
    SecKeychainItemRef item = NULL;
    if (SecKeychainFindGenericPassword(NULL, (UInt32)strlen(service), service,
        (UInt32)strlen(account), account, NULL, NULL, &item) == errSecSuccess) {
        SecKeychainItemDelete(item);
        CFRelease(item);
    }
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

const keychainService = "com.djonehub.native.sms-mail"

type keychain struct{}

// New passwords use a fresh random account ID. The old item remains usable until the settings commit.
func (keychain) put(id, password string) error {
	service, account, secret := C.CString(keychainService), C.CString(id), C.CString(password)
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(account))
	defer C.free(unsafe.Pointer(secret))
	status := C.SecKeychainAddGenericPassword(nil, C.UInt32(len(keychainService)), service,
		C.UInt32(len(id)), account, C.UInt32(len(password)), unsafe.Pointer(secret), nil)
	if status != C.errSecSuccess {
		return errors.New("无法将 SMTP 授权码保存到登录钥匙串")
	}
	return nil
}

func (keychain) get(id string) (string, error) {
	service, account := C.CString(keychainService), C.CString(id)
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(account))
	var size C.UInt32
	var data unsafe.Pointer
	status := C.SecKeychainFindGenericPassword(nil, C.UInt32(len(keychainService)), service,
		C.UInt32(len(id)), account, &size, &data, nil)
	if status != C.errSecSuccess {
		return "", errors.New("无法读取 SMTP 授权码，请解锁登录钥匙串或重新保存授权码")
	}
	defer C.SecKeychainItemFreeContent(nil, data)
	return C.GoStringN((*C.char)(data), C.int(size)), nil
}

func (keychain) remove(id string) {
	service, account := C.CString(keychainService), C.CString(id)
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(account))
	C.deleteMailPassword(service, account)
}
