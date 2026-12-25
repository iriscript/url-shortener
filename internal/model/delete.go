package model

// DeleteRecord is one short link scheduled for deletion. It travels from
// handler.URLHandler.DeleteUserURLs through deleter.Deleter to the repository,
// which only marks a record deleted when UserID matches its owner.
type DeleteRecord struct {
	// ID is the short identifier to delete, without the base URL.
	ID string
	// UserID is the user who asked for the deletion.
	UserID string
}
