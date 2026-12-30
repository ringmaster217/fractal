package catalog

import "context"

// What the scanner does when an item appears, changes or disappears.

func (s *Service) itemAdded(ctx context.Context, libraryID, id string)   {}
func (s *Service) itemUpdated(ctx context.Context, libraryID, id string) {}
func (s *Service) itemRemoved(ctx context.Context, libraryID, id string) {}
