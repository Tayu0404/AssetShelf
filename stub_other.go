//go:build !windows

package main

import "errors"

// Windows 以外ではテスト用にだけビルドする（実行は Windows のみ）。

func protect([]byte) ([]byte, error)   { return nil, errors.New("Windows でのみ使えます") }
func unprotect([]byte) ([]byte, error) { return nil, errors.New("Windows でのみ使えます") }
func openBrowser(string)               {}
func osVersion() string                { return "非 Windows" }
