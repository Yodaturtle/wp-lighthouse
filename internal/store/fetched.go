package store

// FetchedFile is an archive Lighthouse fetched from a site and keeps for download.
type FetchedFile struct {
	ItemID    int64  `json:"item_id"`
	JobID     int64  `json:"job_id"`
	SiteID    string `json:"site_id"`
	SiteName  string `json:"site_name"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	File      string `json:"-"` // name in the folder of fetched files
	CreatedBy string `json:"created_by"`
	CreatedAt int64  `json:"created_at"`
}

const fetchedCols = `item_id,job_id,site_id,site_name,name,size,sha256,file,created_by,created_at`

func scanFetched(r interface{ Scan(...any) error }) (FetchedFile, error) {
	var f FetchedFile
	err := r.Scan(&f.ItemID, &f.JobID, &f.SiteID, &f.SiteName, &f.Name, &f.Size, &f.SHA256, &f.File, &f.CreatedBy, &f.CreatedAt)
	return f, err
}

// AddFetchedFile notes an archive that was fetched by a part of a job.
func (s *Store) AddFetchedFile(f FetchedFile) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO fetched_files(`+fetchedCols+`) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		f.ItemID, f.JobID, f.SiteID, f.SiteName, f.Name, f.Size, f.SHA256, f.File, f.CreatedBy, f.CreatedAt)
	return err
}

// FetchedFile returns the archive a part of a job fetched.
func (s *Store) FetchedFile(itemID int64) (FetchedFile, error) {
	return scanFetched(s.db.QueryRow(`SELECT `+fetchedCols+` FROM fetched_files WHERE item_id=?`, itemID))
}

// FetchedFiles lists the archives of a job, or all of them for job 0.
func (s *Store) FetchedFiles(jobID int64) ([]FetchedFile, error) {
	rows, err := s.db.Query(`SELECT `+fetchedCols+` FROM fetched_files WHERE ?=0 OR job_id=? ORDER BY item_id`, jobID, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FetchedFile{}
	for rows.Next() {
		f, err := scanFetched(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// DeleteFetchedFile forgets an archive; its file is removed by the caller.
func (s *Store) DeleteFetchedFile(itemID int64) error {
	_, err := s.db.Exec(`DELETE FROM fetched_files WHERE item_id=?`, itemID)
	return err
}
