package persist

import "errors"

func errLeadNameRequired() error { return errors.New("lead: name required") }

func errLeadBadLimit() error { return errors.New("lead: positive limit required") }

func errSinkRequired() error { return errors.New("contacts: tenant and contact ID required") }

func errSinkBadLimit() error { return errors.New("contacts: positive limit required") }
