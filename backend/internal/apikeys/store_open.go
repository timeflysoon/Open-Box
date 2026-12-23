package apikeys

import "github.com/timeflysoon/Open-Box/backend/internal/store"

func storeOpen(dataDir string) (*store.Store, error) {
	return store.Open(dataDir)
}
