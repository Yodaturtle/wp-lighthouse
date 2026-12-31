package api

import "lighthouse/internal/auth"

func (s *Server) gatewaysList(c *reqCtx) (any, error) {
	list, err := s.app.ViewGateways()
	if err != nil {
		return nil, err
	}
	return map[string]any{"gateways": list}, nil
}

type gatewayInput struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	// Extra are allowed targets besides the hosts of the sites.
	Extra []string `json:"extra"`
}

// gatewayCreate stores a gateway; the answer holds its token once, for the container.
func (s *Server) gatewayCreate(c *reqCtx) (any, error) {
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	var in gatewayInput
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	g, token, err := s.app.CreateGateway(in.Name, in.URL, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"gateway": g, "token": token}, nil
}

func (s *Server) gatewayUpdate(c *reqCtx) (any, error) {
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	var in gatewayInput
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	g, err := s.app.UpdateGateway(c.r.PathValue("id"), in.Name, in.URL, in.Extra, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"gateway": g}, nil
}

func (s *Server) gatewayDelete(c *reqCtx) (any, error) {
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	return nil, s.app.DeleteGateway(c.r.PathValue("id"), c.actor(), c.ip)
}

func (s *Server) gatewayTokenShow(c *reqCtx) (any, error) {
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	token, err := s.app.RevealGatewayToken(c.r.PathValue("id"), c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"token": token}, nil
}

func (s *Server) gatewayTokenRotate(c *reqCtx) (any, error) {
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	token, err := s.app.RotateGatewayToken(c.r.PathValue("id"), c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"token": token}, nil
}

func (s *Server) gatewayCheck(c *reqCtx) (any, error) {
	g, err := s.app.CheckGateway(c.r.Context(), c.r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"gateway": s.app.ViewGateway(g)}, nil
}

// siteRoute sets how Lighthouse reaches a site: directly or through a gateway.
func (s *Server) siteRoute(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	var in struct {
		Route string `json:"route"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.app.SetSiteRoute(site, in.Route, c.actor(), c.ip); err != nil {
		return nil, err
	}
	fresh, err := s.app.Store.Site(site.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"route": fresh.Route}, nil
}
