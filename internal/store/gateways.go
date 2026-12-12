package store

import "database/sql"

// Gateway is a second place in the network through which Lighthouse reaches sites. Secret
// holds the shared token, encrypted with the key of the installation.
type Gateway struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	Secret     string `json:"-"`
	CreatedAt  int64  `json:"created_at"`
	CreatedBy  string `json:"created_by"`
	CheckedAt  int64  `json:"checked_at"`
	CheckError string `json:"check_error"`
	Version    string `json:"version"`
	Sites      int    `json:"sites"`
}

const gatewayCols = `id, name, url, secret, created_at, created_by, checked_at, check_error, version,
 (SELECT COUNT(*) FROM sites s WHERE s.route='gw:'||gateways.id OR s.route='auto:'||gateways.id)`

func scanGateway(r *sql.Rows) (Gateway, error) {
	var g Gateway
	err := r.Scan(&g.ID, &g.Name, &g.URL, &g.Secret, &g.CreatedAt, &g.CreatedBy, &g.CheckedAt, &g.CheckError, &g.Version, &g.Sites)
	return g, err
}

// Gateways lists the gateways by name.
func (s *Store) Gateways() ([]Gateway, error) {
	return queryAll(s.db, scanGateway, `SELECT `+gatewayCols+` FROM gateways ORDER BY name COLLATE NOCASE`)
}

// Gateway loads one gateway.
func (s *Store) Gateway(id string) (Gateway, error) {
	return one(queryAll(s.db, scanGateway, `SELECT `+gatewayCols+` FROM gateways WHERE id=?`, id))
}

// CreateGateway stores a new gateway.
func (s *Store) CreateGateway(g Gateway) error {
	_, err := s.db.Exec(`INSERT INTO gateways(id, name, url, secret, created_at, created_by) VALUES(?,?,?,?,?,?)`, g.ID, g.Name, g.URL, g.Secret, now(), g.CreatedBy)
	if err == nil {
		s.changed("gateways")
	}
	return err
}

// UpdateGateway changes name and address of a gateway.
func (s *Store) UpdateGateway(id, name, url string) error {
	_, err := s.db.Exec(`UPDATE gateways SET name=?, url=? WHERE id=?`, name, url, id)
	if err == nil {
		s.changed("gateways")
	}
	return err
}

// SetGatewaySecret replaces the token of a gateway.
func (s *Store) SetGatewaySecret(id, secret string) error {
	_, err := s.db.Exec(`UPDATE gateways SET secret=?, checked_at=0, check_error='', version='' WHERE id=?`, secret, id)
	if err == nil {
		s.changed("gateways")
	}
	return err
}

// SetGatewayCheck notes the result of the last test of a gateway.
func (s *Store) SetGatewayCheck(id, problem, version string) {
	if _, err := s.db.Exec(`UPDATE gateways SET checked_at=?, check_error=?, version=? WHERE id=?`, now(), problem, version, id); err == nil {
		s.changed("gateways")
	}
}

// DeleteGateway removes a gateway; the sites that used it are reached directly again.
func (s *Store) DeleteGateway(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE sites SET route='' WHERE route=? OR route=?`, "gw:"+id, "auto:"+id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM gateways WHERE id=?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.changed("gateways")
	s.changed("sites")
	return nil
}

// SetSiteRoute stores how Lighthouse reaches a site.
func (s *Store) SetSiteRoute(id, route string) error {
	_, err := s.db.Exec(`UPDATE sites SET route=? WHERE id=?`, route, id)
	if err == nil {
		s.changed("sites")
	}
	return err
}
