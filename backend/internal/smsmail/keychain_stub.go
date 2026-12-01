//go:build !darwin || !cgo

package smsmail

import "errors"

type keychain struct{}

func (keychain) put(string, string) error   { return errors.New("需要 macOS 登录钥匙串") }
func (keychain) get(string) (string, error) { return "", errors.New("需要 macOS 登录钥匙串") }
func (keychain) remove(string)              {}
