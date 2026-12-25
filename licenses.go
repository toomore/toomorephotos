package main

import (
	"context"
	"log"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/toomore/toomorephotos/flickr"
)

const (
	licenseFirstTry = 5 * time.Second
	licenseRetry    = time.Minute
)

// licenseTable maps Flickr's license ids to names and links. It is empty until
// Flickr has answered once; photo pages leave the license out meanwhile.
type licenseTable struct {
	m atomic.Pointer[map[string]flickr.License]
}

func (t *licenseTable) get(id string) flickr.License {
	if t == nil {
		return flickr.License{}
	}
	m := t.m.Load()
	if m == nil {
		return flickr.License{}
	}
	return (*m)[id]
}

func (t *licenseTable) load(ctx context.Context, api *flickrAPI) error {
	list, err := api.licenses(ctx)
	if err != nil {
		return err
	}
	m := make(map[string]flickr.License, len(list))
	for _, l := range list {
		if l.URL == "" {
			l.URL = "https://toomore.net/"
		}
		m[strconv.FormatInt(l.ID, 10)] = l
	}
	t.m.Store(&m)
	log.Printf("Licenses: %d 種", len(m))
	return nil
}

// start tries once before the site opens and then keeps trying in the
// background: an outage at Flickr must not keep the site from starting.
func (t *licenseTable) start(ctx context.Context, api *flickrAPI, retry time.Duration) {
	first, cancel := context.WithTimeout(ctx, licenseFirstTry)
	err := t.load(first, api)
	cancel()
	if err == nil {
		return
	}
	log.Println("Licenses: 讀取失敗，稍後重試:", err)
	go func() {
		tick := time.NewTicker(retry)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if t.load(ctx, api) == nil {
					return
				}
			}
		}
	}()
}
