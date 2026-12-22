// SPDX-License-Identifier: MPL-2.0

package client

import "sync"

type keyedMutex struct{ m sync.Map }

// Lock serializes changes to one remote object. Terraform applies resources in
// parallel, but the platform rolls out one change of a service at a time.
func (c *Client) Lock(key string) (unlock func()) {
	v, _ := c.locks.m.LoadOrStore(key, &sync.Mutex{})
	mu, _ := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}
