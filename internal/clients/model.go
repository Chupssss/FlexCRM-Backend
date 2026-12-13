package clients

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"time"
)

type Client struct {
	ID              uuid.UUID `json:"id"`
	Type            string    `json:"client_type"`
	FirstName       *string   `json:"first_name"`
	LastName        *string   `json:"last_name"`
	CompanyName     *string   `json:"company_name"`
	Email           *string   `json:"email"`
	Phone           *string   `json:"phone"`
	ResponsibleName *string   `json:"responsible_user_name"`
}

type ClientDetail struct {
	Client
	Position      *string      `json:"position"`
	Source        *string      `json:"source"`
	MiddleName    *string      `json:"middle_name"`
	ResponsibleID *uuid.UUID   `json:"responsible_user_id"`
	Description   *string      `json:"description"`
	LastComment   *LastComment `json:"last_comment"`
	Tags          []string     `json:"tags"`
	Contacts      []Contact    `json:"contacts"`
	CreatedAt     time.Time    `json:"created_at"`
	UpdatedAt     time.Time    `json:"updated_at"`
}

type ClientInput struct {
	Position      *string    `json:"position"`
	Source        *string    `json:"source"`
	Type          string     `json:"client_type"`
	FirstName     *string    `json:"first_name"`
	LastName      *string    `json:"last_name"`
	MiddleName    *string    `json:"middle_name"`
	CompanyName   *string    `json:"company_name"`
	Email         *string    `json:"email"`
	Phone         *string    `json:"phone"`
	ResponsibleID *uuid.UUID `json:"responsible_user_id"`
	Description   *string    `json:"description"`
}

type Contact struct {
	ID        uuid.UUID `json:"id"`
	FirstName string    `json:"first_name"`
	LastName  *string   `json:"last_name"`
	Position  *string   `json:"position"`
	Email     *string   `json:"email"`
	Phone     *string   `json:"phone"`
	IsPrimary bool      `json:"is_primary"`
}

type ContactInput struct {
	FirstName string  `json:"first_name"`
	LastName  *string `json:"last_name"`
	Position  *string `json:"position"`
	Email     *string `json:"email"`
	Phone     *string `json:"phone"`
	IsPrimary bool    `json:"is_primary"`
}

func (input *ContactInput) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if value, exists := fields["is_primary"]; exists && bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		return fmt.Errorf("is_primary must be a boolean")
	}
	type contactInput ContactInput
	var decoded contactInput
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return err
	}
	*input = ContactInput(decoded)
	return nil
}

type User struct {
	ID        uuid.UUID `json:"id"`
	FirstName string    `json:"first_name"`
	LastName  *string   `json:"last_name"`
}

type LastComment struct {
	Text       string    `json:"text"`
	AuthorName string    `json:"author_name"`
	CreatedAt  time.Time `json:"created_at"`
}

type Comment struct {
	ID       uuid.UUID `json:"id"`
	AuthorID uuid.UUID `json:"author_id"`
	LastComment
	UpdatedAt time.Time `json:"updated_at"`
}

type Tag struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type Filter struct {
	Search        string
	Type          string
	ResponsibleID *uuid.UUID
}

type Profile struct {
	Client
	Position      *string          `json:"position"`
	Source        *string          `json:"source"`
	MiddleName    *string          `json:"middle_name"`
	ResponsibleID *uuid.UUID       `json:"responsible_user_id"`
	Description   *string          `json:"description"`
	LastComment   *LastComment     `json:"last_comment"`
	Tags          []string         `json:"tags"`
	Contacts      []ProfileContact `json:"contacts"`
}

type ProfileContact struct {
	ID        uuid.UUID `json:"id"`
	FirstName string    `json:"first_name"`
	LastName  *string   `json:"last_name"`
	Phone     *string   `json:"phone"`
	Email     *string   `json:"email"`
	Position  *string   `json:"position"`
}

func profileFromDetail(detail *ClientDetail) Profile {
	profile := Profile{
		Position:      detail.Position,
		Source:        detail.Source,
		MiddleName:    detail.MiddleName,
		ResponsibleID: detail.ResponsibleID,
		Client:        detail.Client,
		Description:   detail.Description,
		LastComment:   detail.LastComment,
		Tags:          make([]string, 0, len(detail.Tags)),
		Contacts:      make([]ProfileContact, 0, len(detail.Contacts)),
	}
	profile.Tags = append(profile.Tags, detail.Tags...)
	if detail.Type == "COMPANY" {
		for _, contact := range detail.Contacts {
			profile.Contacts = append(profile.Contacts, ProfileContact{
				ID:        contact.ID,
				FirstName: contact.FirstName,
				LastName:  contact.LastName,
				Phone:     contact.Phone,
				Email:     contact.Email,
				Position:  contact.Position,
			})
		}
	}
	return profile
}
