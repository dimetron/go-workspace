package natwatch

func lookupBy(dial dialer) lookuper { return &plainResolver{dial} }
