package api

import (
	"lighthouse/internal/app"
	"lighthouse/internal/store"
)

// bundles lists the bundles for everybody who may see the repository.
func (s *Server) bundles(c *reqCtx) (any, error) {
	if err := s.requireRepoRead(c); err != nil {
		return nil, err
	}
	return s.app.Store.Bundles()
}

// bundleSave creates a bundle or, with an ID in the path, replaces it.
func (s *Server) bundleSave(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	var in store.Bundle
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	in.ID = 0
	if c.r.PathValue("id") != "" {
		id, err := c.pathInt("id")
		if err != nil {
			return nil, err
		}
		in.ID = id
	}
	return s.app.SaveBundle(in, c.actor())
}

func (s *Server) bundleDelete(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	return nil, s.app.DeleteBundle(id, c.actor())
}

// sourceAdd loads a package from an address into the repository and keeps the address at its plugin.
func (s *Server) sourceAdd(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	var in struct {
		URL string `json:"url"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	res, err := s.app.AddSource(c.r.Context(), in.URL, c.actor())
	if err != nil {
		return nil, err
	}
	return res, nil
}

// ownPlugin returns the plugin of the path for somebody who maintains the repository.
func (s *Server) ownPlugin(c *reqCtx) (store.Plugin, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return store.Plugin{}, err
	}
	id, err := c.pathInt("id")
	if err != nil {
		return store.Plugin{}, err
	}
	return s.app.Store.Plugin(id)
}

func (s *Server) sourceSet(c *reqCtx) (any, error) {
	plugin, err := s.ownPlugin(c)
	if err != nil {
		return nil, err
	}
	var in app.SourceInput
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	return s.app.SetSource(c.r.Context(), plugin, in, c.actor())
}

func (s *Server) sourceCheck(c *reqCtx) (any, error) {
	plugin, err := s.ownPlugin(c)
	if err != nil {
		return nil, err
	}
	return s.app.CheckSource(c.r.Context(), plugin, c.actor(), false)
}

func (s *Server) sourceRemove(c *reqCtx) (any, error) {
	plugin, err := s.ownPlugin(c)
	if err != nil {
		return nil, err
	}
	return nil, s.app.RemoveSource(plugin, c.actor())
}
