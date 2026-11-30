// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

//go:build listprobe

package fileaccess

import (
	"context"

	"github.com/micavoss/goarmin/pkg/garmin/smart"
	"github.com/micavoss/goarmin/pkg/garmin/watch"
)

// ProbeCall sends one FileAccess request on the engine's connection and returns the answer.
// Only in listprobe builds (hack/listprobe), for read-only listing experiments.
func (e *Engine) ProbeCall(ctx context.Context, req smart.FileAccess) (smart.FileAccess, error) {
	return e.call(ctx, req)
}

// ProbeItem turns a listed reference into an Item the way a sync does (type names included).
func (e *Engine) ProbeItem(ref smart.ItemReference) (Item, bool) { return e.item(ref) }

// ProbeConn is the engine's watch connection (listprobe builds only).
func (e *Engine) ProbeConn() *watch.Conn { return e.conn }
